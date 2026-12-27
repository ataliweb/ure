package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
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

	cmd := exec.CommandContext(ctx, opts.Command, opts.Args...)
	var stdoutBuf, stderrBuf bytes.Buffer
	if opts.CaptureOutput {
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stderrBuf
	} else {
		cmd.Stdout = io.Writer(os.Stdout)
		cmd.Stderr = io.Writer(os.Stderr)
	}
	runErr := cmd.Run()
	exitCode := 0
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			exitCode = ee.ExitCode()
		} else {
			exitCode = 1
		}
	}

	diff, derr := g.checkpoints.Diff(ctx, baseRec.ID, "working")
	if derr != nil {
		return nil, derr
	}

	var violations []string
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
	if len(violations) > 0 && opts.AutoRevert {
		_, rerr := g.recovery.Execute(ctx, recovery.ExecuteOptions{
			CheckpointID:  baseRec.ID,
			Approve:       true, // Guard rollback reverts untrusted agent mutations back to guard's own baseline.
			SkipSafety:    true,
			CorrelationID: opts.CorrelationID,
			Actor:         opts.Actor,
		})
		if rerr != nil {
			return nil, rerr
		}
		reverted = true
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
	if len(violations) > 0 {
		return report, uerr.Policy(fmt.Sprintf("agent guard detected %d policy violation(s): %v", len(violations), violations))
	}
	return report, nil
}
