package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/universal-recovery-engine/ure/internal/audit"
	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
	"github.com/universal-recovery-engine/ure/internal/resource"
)

// Guard wraps untrusted/autonomous AI agent commands with deterministic baseline checkpoints,
// blast-radius & Shannon entropy anomaly checks, and automatic rollback on violation.
type Guard struct {
	store       meta.MetadataStore
	checkpoints *checkpoint.Manager
	recovery    *recovery.Orchestrator
	audit       *audit.Ledger
}

func NewGuard(store meta.MetadataStore, chk *checkpoint.Manager, rec *recovery.Orchestrator, ledger *audit.Ledger) *Guard {
	return &Guard{
		store:       store,
		checkpoints: chk,
		recovery:    rec,
		audit:       ledger,
	}
}

type GuardOptions struct {
	Label           string
	DenyGlobs       []string
	MaxDeleted      int     // < 0 disables limit
	MaxEntropyDelta float64 // <= 0 uses policy default
	AutoRevert      bool
	Command         string
	Args            []string
	CaptureOutput   bool // true when --json mode is active so stdout stays pure JSON
	Approve         bool
	CorrelationID   string
	Actor           string
}

type GuardReport struct {
	BaselineCheckpointID string                 `json:"baseline_checkpoint_id"`
	Command              string                 `json:"command"`
	CommandExitCode      int                    `json:"command_exit_code"`
	CommandStdout        string                 `json:"command_stdout,omitempty"`
	CommandStderr        string                 `json:"command_stderr,omitempty"`
	Violations           []string               `json:"violations"`
	Reverted             bool                   `json:"reverted"`
	Diff                 *checkpoint.DiffReport `json:"diff"`
	DurationMS           int64                  `json:"duration_ms"`
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func withoutSecrets(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		// Everything of ours goes: keys, API token, and S3 and PostgreSQL credentials.
		if !strings.HasPrefix(strings.ToUpper(kv), "URE_") {
			out = append(out, kv)
		}
	}
	return out
}

// deniedExcluded fingerprints the files that a deny glob names but a resource excludes. They are not in
// the baseline, so changes to them can only be reported, not reverted.
func (g *Guard) deniedExcluded(ctx context.Context, deny []string) map[string]string {
	out := make(map[string]string)
	if len(deny) == 0 {
		return out
	}
	resources, err := g.store.ListResources(ctx)
	if err != nil {
		return out
	}
	for _, r := range resources {
		if r.Kind != "directory" || len(r.Excludes) == 0 {
			continue
		}
		_, covered, err := resource.ScanResource(r, resource.SymlinkAny, g.checkpoints.StorageDir())
		if err != nil {
			continue
		}
		inBaseline := make(map[string]bool, len(covered))
		for _, f := range covered {
			inBaseline[f.RelPath] = true
		}
		r.Excludes = nil
		_, all, err := resource.ScanResource(r, resource.SymlinkAny, g.checkpoints.StorageDir())
		if err != nil {
			continue
		}
		for _, f := range all {
			if inBaseline[f.RelPath] || !resource.MatchAnyGlob(f.RelPath, deny) {
				continue
			}
			print := "link:" + f.SymlinkTarget
			if !f.IsSymlink {
				if print, _, err = checkpoint.HashFile("sha256", f.AbsPath); err != nil {
					print = "unreadable"
				}
			}
			out[r.ID+": "+f.RelPath] = print
		}
	}
	return out
}

func (g *Guard) Run(ctx context.Context, opts GuardOptions) (*GuardReport, error) {
	if opts.Command == "" {
		return nil, uerr.InvalidInput("agent guard requires a command after '--'")
	}
	start := time.Now()
	pol, err := g.store.GetPolicy(ctx)
	if err != nil {
		return nil, err
	}
	maxEntDelta := opts.MaxEntropyDelta
	if maxEntDelta <= 0 {
		maxEntDelta = pol.MaxEntropyDelta
	}

	baseRec, _, err := g.checkpoints.Create(ctx, checkpoint.CreateOptions{
		Label:         "agent-guard:" + opts.Label,
		Tags:          map[string]string{"ure.agent_guard": "true"},
		CorrelationID: opts.CorrelationID,
		Actor:         opts.Actor,
	})
	if err != nil {
		return nil, err
	}

	excludedBefore := g.deniedExcluded(ctx, opts.DenyGlobs)

	cmd := exec.CommandContext(ctx, opts.Command, opts.Args...)
	var stdoutBuf, stderrBuf bytes.Buffer
	if opts.CaptureOutput {
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stderrBuf
	} else {
		cmd.Stdin = os.Stdin
		cmd.Stdout = io.Writer(os.Stdout)
		cmd.Stderr = io.Writer(os.Stderr)
	}
	// The agent must not inherit the secrets that protect the workspace it is being guarded against.
	cmd.Env = withoutSecrets(os.Environ())
	cmd.WaitDelay = 5 * time.Second // do not hang on output pipes kept open by orphaned grandchildren
	killRest, runErr := startGrouped(cmd, !opts.CaptureOutput && isTerminal(os.Stdin))
	if runErr == nil {
		runErr = cmd.Wait()
		killRest()
	}
	// Cancelling the guard stops the command; inspecting and reverting its changes must still happen.
	ctx = context.WithoutCancel(ctx)
	if cmd.ProcessState == nil {
		return nil, uerr.InvalidInputf("agent command %q could not be started: %v", opts.Command, runErr)
	}
	exitCode := cmd.ProcessState.ExitCode()

	diff, derr := g.checkpoints.Diff(ctx, baseRec.ID, "working")
	var violations []string
	if derr != nil {
		// Changes that cannot be inspected cannot be trusted.
		violations = append(violations, "workspace could not be inspected: "+derr.Error())
		diff = &checkpoint.DiffReport{BaseID: baseRec.ID, TargetID: "working"}
	}
	// Deny-glob & immutable-glob checks.
	allChanged := make([]string, 0, diff.TotalChangedFiles)
	for _, e := range diff.Added {
		allChanged = append(allChanged, e.RelPath)
	}
	for _, e := range diff.Modified {
		allChanged = append(allChanged, e.RelPath)
	}
	for _, e := range diff.Deleted {
		allChanged = append(allChanged, e.RelPath)
	}
	for _, p := range allChanged {
		if len(opts.DenyGlobs) > 0 && resource.MatchAnyGlob(p, opts.DenyGlobs) {
			violations = append(violations, "deny_glob violation: "+p)
		}
	}
	excludedAfter := g.deniedExcluded(ctx, opts.DenyGlobs)
	for p, print := range excludedAfter {
		if excludedBefore[p] != print {
			violations = append(violations, "deny_glob violation in an excluded file, which cannot be reverted: "+p)
		}
	}
	for p := range excludedBefore {
		if _, ok := excludedAfter[p]; !ok {
			violations = append(violations, "deny_glob violation in an excluded file, which cannot be reverted: "+p)
		}
	}
	for _, p := range diff.ImmutableViolations {
		violations = append(violations, "immutable_glob violation: "+p)
	}
	if opts.MaxDeleted >= 0 && len(diff.Deleted) > opts.MaxDeleted {
		violations = append(violations, fmt.Sprintf("deleted files %d exceeds max_deleted %d", len(diff.Deleted), opts.MaxDeleted))
	}
	if maxEntDelta > 0 && (diff.EntropyDelta > maxEntDelta || diff.MaxFileEntropyDelta > maxEntDelta) {
		violations = append(violations, fmt.Sprintf("entropy spike detected (avg_delta=%.3f, max_file_delta=%.3f, limit=%.3f)",
			diff.EntropyDelta, diff.MaxFileEntropyDelta, maxEntDelta))
	}

	reverted := false
	var revertErr error
	if len(violations) > 0 && opts.AutoRevert {
		_, rerr := g.recovery.Execute(ctx, recovery.ExecuteOptions{
			CheckpointID:  baseRec.ID,
			Approve:       true, // Guard rollback reverts untrusted agent mutations back to guard's own baseline.
			SkipSafety:    true,
			OwnBaseline:   true,
			CorrelationID: opts.CorrelationID,
			Actor:         opts.Actor,
		})
		revertErr = rerr
		reverted = rerr == nil
	}

	report := &GuardReport{
		BaselineCheckpointID: baseRec.ID,
		Command:              opts.Command,
		CommandExitCode:      exitCode,
		CommandStdout:        stdoutBuf.String(),
		CommandStderr:        stderrBuf.String(),
		Violations:           violations,
		Reverted:             reverted,
		Diff:                 diff,
		DurationMS:           time.Since(start).Milliseconds(),
	}

	if g.audit != nil {
		_, _ = g.audit.Log(ctx, opts.CorrelationID, "agent.guard", opts.Actor, map[string]any{
			"label":      opts.Label,
			"baseline":   baseRec.ID,
			"exit_code":  exitCode,
			"violations": violations,
			"reverted":   reverted,
		})
	}
	if revertErr != nil {
		return report, uerr.Wrap(uerr.CodeFor(revertErr), uerr.ExitCodeFor(revertErr),
			fmt.Sprintf("agent guard detected violations %v but could not revert to baseline %s", violations, baseRec.ID), revertErr)
	}
	if len(violations) > 0 {
		return report, uerr.Policy(fmt.Sprintf("agent guard detected %d policy violation(s), reverted=%t: %v", len(violations), reverted, violations))
	}
	return report, nil
}
