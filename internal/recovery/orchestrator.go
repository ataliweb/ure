package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/universal-recovery-engine/ure/internal/audit"
	"github.com/universal-recovery-engine/ure/internal/cas"
	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/config"
	"github.com/universal-recovery-engine/ure/internal/crypto"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/health"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/policy"
	"github.com/universal-recovery-engine/ure/internal/resource"
)

// State represents one of the canonical WAIJ recovery state machine states.
type State string

const (
	StateInit               State = "INIT"
	StateValidatingPolicy   State = "VALIDATING_POLICY"
	StateVerifyingSource    State = "VERIFYING_SOURCE"
	StateSafetyCheckpointed State = "SAFETY_CHECKPOINTED"
	StateStagingArtifacts   State = "STAGING_ARTIFACTS"
	StateVerifyingStaged    State = "VERIFYING_STAGED"
	StatePreCommitBarrier   State = "PRE_COMMIT_BARRIER"
	StateAtomicSwapping     State = "ATOMIC_SWAPPING"
	StateProbingHealth      State = "PROBING_HEALTH"
	StateCommitted          State = "COMMITTED"
	StateRollingBack        State = "ROLLING_BACK"
	StateRolledBack         State = "ROLLED_BACK"
	StateQuarantined        State = "QUARANTINED"
)

func (s State) IsTerminal() bool {
	return s == StateCommitted || s == StateRolledBack || s == StateQuarantined
}

// FaultInjector allows deterministic crash/chaos tests to inject hard failures at exact WAIJ states.
// Returning a non-nil error halts immediately leaving the journal persisted in `state` (simulating SIGKILL).
type FaultInjector func(state State, opID string) error

// SwappedEntry records an individual filesystem mutation performed during ATOMIC_SWAPPING
// so rollback and doctor --heal can restore exact prior state.
type SwappedEntry struct {
	ResourceID    string `json:"resource_id"`
	TargetPath    string `json:"target_path"`
	BackupPath    string `json:"backup_path,omitempty"`
	Action        string `json:"action"` // replace, create, delete, postgres
	ExistedBefore bool   `json:"existed_before"`
	Applied       bool   `json:"applied"`
	// Metadata of the live file as it was before the recovery.
	Mode        uint32 `json:"mode,omitempty"`
	ModTimeNano int64  `json:"mod_time_nano,omitempty"`
	LinkTarget  string `json:"link_target,omitempty"`
	WasDir      bool   `json:"was_dir,omitempty"`
	// ResourceKind is set on the entry of a database itself (sqlite, postgres).
	ResourceKind string `json:"resource_kind,omitempty"`
	// RemovedDirs lists the empty subdirectories, parents first, of a directory that a file replaced.
	RemovedDirs []string `json:"removed_dirs,omitempty"`
	// CreatedDirs lists parent directories the recovery had to create, deepest first.
	CreatedDirs []string `json:"created_dirs,omitempty"`
}

// Journal is the durable Write-Ahead Intent Journal persisted at `<storage>/journal/<op_id>.json`.
type Journal struct {
	OpID                    string          `json:"op_id"`
	Kind                    string          `json:"kind"`
	TargetCheckpointID      string          `json:"target_checkpoint_id"`
	PreRecoveryCheckpointID string          `json:"pre_recovery_checkpoint_id,omitempty"`
	State                   State           `json:"state"`
	History                 []StateEvent    `json:"history"`
	SwappedFiles            []SwappedEntry  `json:"swapped_files,omitempty"`
	HealthResults           []health.Result `json:"health_results,omitempty"`
	Error                   string          `json:"error,omitempty"`
	StartedAt               string          `json:"started_at"`
	UpdatedAt               string          `json:"updated_at"`
	CompletedAt             string          `json:"completed_at,omitempty"`
	// SupersededBy names a later committed recovery that made rolling this one back unsafe.
	SupersededBy string `json:"superseded_by,omitempty"`
}

type StateEvent struct {
	State     State  `json:"state"`
	Timestamp string `json:"timestamp"`
}

// Orchestrator implements two-phase staged atomic recovery, doctor reconciliation, and isolated rehearsals.
type Orchestrator struct {
	layout        config.Layout
	cfg           *config.Config
	store         meta.MetadataStore
	cas           cas.ObjectStore
	checkpoints   *checkpoint.Manager
	policy        *policy.Evaluator
	health        *health.Evaluator
	audit         *audit.Ledger
	faultInjector FaultInjector
}

func NewOrchestrator(
	layout config.Layout,
	cfg *config.Config,
	store meta.MetadataStore,
	objStore cas.ObjectStore,
	chkMgr *checkpoint.Manager,
	pol *policy.Evaluator,
	ledger *audit.Ledger,
) *Orchestrator {
	return &Orchestrator{
		layout:      layout,
		cfg:         cfg,
		store:       store,
		cas:         objStore,
		checkpoints: chkMgr,
		policy:      pol,
		health:      health.NewEvaluator(),
		audit:       ledger,
	}
}

// SetFaultInjector installs a deterministic crash-injection hook (used in chaos testing).
func (o *Orchestrator) SetFaultInjector(fn FaultInjector) {
	o.faultInjector = fn
}

type PlanReport struct {
	CheckpointID     string                 `json:"checkpoint_id"`
	Label            string                 `json:"label"`
	PolicyAllowed    bool                   `json:"policy_allowed"`
	PolicyReason     string                 `json:"policy_reason,omitempty"`
	RequiresApproval bool                   `json:"requires_approval"`
	Signed           bool                   `json:"signed"`
	Resources        []string               `json:"resources"`
	Diff             *checkpoint.DiffReport `json:"diff"`
	EstimatedBytes   int64                  `json:"estimated_bytes"`
}

type ExecuteOptions struct {
	CheckpointID string
	Approve      bool
	SkipSafety   bool
	HealthProbes []health.Probe
	PubKeyPath   string
	// OwnBaseline marks a revert to a baseline that the same guard session or transaction captured
	// itself. Approval, signature and rate rules govern operator recoveries, not such reverts.
	OwnBaseline   bool
	CorrelationID string
	Actor         string
}

type ExecuteReport struct {
	OpID                    string          `json:"op_id"`
	State                   State           `json:"state"`
	TargetCheckpointID      string          `json:"target_checkpoint_id"`
	PreRecoveryCheckpointID string          `json:"pre_recovery_checkpoint_id,omitempty"`
	FilesRestored           int             `json:"files_restored"`
	FilesDeleted            int             `json:"files_deleted"`
	HealthResults           []health.Result `json:"health_results,omitempty"`
	RolledBack              bool            `json:"rolled_back"`
	DurationMS              int64           `json:"duration_ms"`
	JournalPath             string          `json:"journal_path"`
}

type RehearseOptions struct {
	CheckpointID string
	KeepSandbox  bool
	HealthProbes []health.Probe
	PubKeyPath   string
}

type RehearseReport struct {
	CheckpointID    string          `json:"checkpoint_id"`
	Passed          bool            `json:"passed"`
	Success         bool            `json:"success"`
	SandboxPath     string          `json:"sandbox_path,omitempty"`
	SandboxCleaned  bool            `json:"sandbox_cleaned"`
	VerifiedFiles   int             `json:"verified_files"`
	SQLiteChecks    int             `json:"sqlite_checks"`
	TotalBytes      int64           `json:"total_bytes"`
	MeasuredRTOMS   int64           `json:"measured_rto_ms"`
	ThroughputMBPS  float64         `json:"throughput_mbps"`
	HealthResults   []health.Result `json:"health_results,omitempty"`
	CertificateHash string          `json:"certificate_hash"`
	Errors          []string        `json:"errors,omitempty"`
}

type DoctorFinding struct {
	OpID        string `json:"op_id"`
	State       State  `json:"state"`
	Kind        string `json:"kind"` // torn_journal, orphan_staging
	ActionTaken string `json:"action_taken,omitempty"`
	Details     string `json:"details"`
}

type DoctorReport struct {
	Healthy  bool            `json:"healthy"`
	Healed   bool            `json:"healed"`
	Findings []DoctorFinding `json:"findings"`
}

func (o *Orchestrator) Plan(ctx context.Context, checkpointID string) (*PlanReport, error) {
	rec, man, err := o.loadTarget(ctx, checkpointID)
	if err != nil {
		return nil, err
	}
	pol, err := o.policy.Get(ctx)
	if err != nil {
		return nil, err
	}
	allowed := true
	reason := ""
	if err := o.policy.CheckRecovery(ctx, rec, false); err != nil {
		allowed = false
		reason = err.Error()
	}
	if _, err := o.liveTargets(ctx, man); err != nil && allowed {
		allowed = false
		reason = err.Error()
	}
	diff, err := o.checkpoints.Diff(ctx, checkpointID, "working")
	if err != nil {
		return nil, err
	}
	if len(diff.ImmutableViolations) > 0 && allowed {
		allowed = false
		reason = immutableRefusal(diff.ImmutableViolations).Error()
	}
	resIDs := make([]string, 0, len(man.Resources))
	for _, r := range man.Resources {
		resIDs = append(resIDs, r.ID)
	}
	return &PlanReport{
		CheckpointID:     checkpointID,
		Label:            rec.Label,
		PolicyAllowed:    allowed,
		PolicyReason:     reason,
		RequiresApproval: pol.RequireApproval,
		Signed:           rec.Signed,
		Resources:        resIDs,
		Diff:             diff,
		EstimatedBytes:   man.LogicalBytes,
	}, nil
}

// CheckOwnBaselinePolicy applies the approval and rate rules to a transaction abort before its
// compensations run. The signature rule does not apply: the engine captured that baseline itself.
func (o *Orchestrator) CheckOwnBaselinePolicy(ctx context.Context, approve bool) error {
	return o.policy.CheckRecovery(ctx, &meta.CheckpointRecord{Signed: true}, approve)
}

func (o *Orchestrator) loadTarget(ctx context.Context, checkpointID string) (*meta.CheckpointRecord, *checkpoint.Manifest, error) {
	rec, err := o.store.GetCheckpoint(ctx, checkpointID)
	if err != nil {
		return nil, nil, err
	}
	man, _, err := o.checkpoints.LoadManifest(ctx, checkpointID)
	if err != nil {
		return nil, nil, err
	}
	return rec, man, nil
}

func immutableRefusal(paths []string) error {
	shown := paths
	if len(shown) > 5 {
		shown = shown[:5]
	}
	return uerr.Policy(fmt.Sprintf("recovery would change %d file(s) protected by immutable_globs (%s); pass --approve to allow it",
		len(paths), strings.Join(shown, ", ")))
}

// liveTarget is a registered resource together with the verified location of its files.
type liveTarget struct {
	meta.Resource
	Root string
}

// liveTargets maps every resource of man to its registration. The registration decides where files are
// written; the path in the manifest is informational, so a manifest cannot redirect a recovery.
func (o *Orchestrator) liveTargets(ctx context.Context, man *checkpoint.Manifest) (map[string]liveTarget, error) {
	registered, err := o.store.ListResources(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]meta.Resource, len(registered))
	for _, r := range registered {
		byID[r.ID] = r
	}
	out := make(map[string]liveTarget, len(man.Resources))
	for _, rm := range man.Resources {
		cur, ok := byID[rm.ID]
		if !ok {
			return nil, uerr.InvalidInputf("resource %q of this checkpoint is not registered; add it again ('ure resource add --id %s --kind %s --path ...') to restore it", rm.ID, rm.ID, rm.Kind)
		}
		if cur.Kind != rm.Kind {
			return nil, uerr.InvalidInputf("resource %q is registered as %s, but the checkpoint holds a %s", rm.ID, cur.Kind, rm.Kind)
		}
		if rm.Kind != "directory" && len(rm.Files) != 1 {
			return nil, uerr.Integrity(fmt.Sprintf("checkpoint holds %d files for the %s resource %q", len(rm.Files), rm.Kind, rm.ID), nil)
		}
		root, err := resource.LiveTarget(cur)
		if err != nil {
			return nil, err
		}
		if _, inside := resource.RelInside(o.layout.Root, root); inside && rm.Kind != "postgres" {
			return nil, uerr.Policy("resource " + rm.ID + " lies inside the URE storage directory")
		}
		out[rm.ID] = liveTarget{cur, root}
	}
	return out, nil
}

func (o *Orchestrator) persistJournal(ctx context.Context, j *Journal, next State, errMsg string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	j.State = next
	j.UpdatedAt = now
	j.Error = errMsg
	if next.IsTerminal() {
		j.CompletedAt = now
	}
	j.History = append(j.History, StateEvent{State: next, Timestamp: now})

	raw, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return uerr.Internal("marshal WAIJ journal", err)
	}
	raw = append(raw, '\n')
	jPath := o.layout.JournalPath(j.OpID)
	if err := config.AtomicWriteFile(jPath, raw, 0o600); err != nil {
		return err
	}
	op := meta.OperationRecord{
		OpID:                    j.OpID,
		Kind:                    j.Kind,
		TargetCheckpointID:      j.TargetCheckpointID,
		PreRecoveryCheckpointID: j.PreRecoveryCheckpointID,
		State:                   string(j.State),
		JournalPath:             jPath,
		Error:                   j.Error,
		StartedAt:               j.StartedAt,
		UpdatedAt:               j.UpdatedAt,
		CompletedAt:             j.CompletedAt,
	}
	// The journal must record the outcome even when the caller has gone away.
	if err := o.store.UpsertOperation(context.WithoutCancel(ctx), op); err != nil {
		return err
	}
	return nil
}

func (o *Orchestrator) checkFault(state State, opID string) error {
	if o.faultInjector != nil {
		return o.faultInjector(state, opID)
	}
	return nil
}

// Execute runs the full 12-state WAIJ two-phase staged atomic recovery orchestrator.
func (o *Orchestrator) Execute(ctx context.Context, opts ExecuteOptions) (*ExecuteReport, error) {
	start := time.Now()
	randHex, err := crypto.RandomHex(4)
	if err != nil {
		return nil, err
	}
	opID := fmt.Sprintf("rec-%s-%s", start.UTC().Format("20060102T150405Z"), randHex)
	jPath := o.layout.JournalPath(opID)
	stageDir := o.layout.OpStagingDir(opID)
	rollbackDir := filepath.Join(stageDir, "rollback")
	artifactsDir := filepath.Join(stageDir, "artifacts")

	j := &Journal{
		OpID:               opID,
		Kind:               "recovery",
		TargetCheckpointID: opts.CheckpointID,
		StartedAt:          start.UTC().Format(time.RFC3339Nano),
	}
	report := &ExecuteReport{
		OpID:               opID,
		TargetCheckpointID: opts.CheckpointID,
		JournalPath:        jPath,
	}

	// State 1: INIT
	if err := o.persistJournal(ctx, j, StateInit, ""); err != nil {
		return nil, err
	}
	if err := o.checkFault(StateInit, opID); err != nil {
		return nil, err
	}

	// State 2: VALIDATING_POLICY
	if err := o.persistJournal(ctx, j, StateValidatingPolicy, ""); err != nil {
		return nil, err
	}
	rec, man, err := o.loadTarget(ctx, opts.CheckpointID)
	if err != nil {
		_ = o.persistJournal(ctx, j, StateRolledBack, err.Error())
		return nil, err
	}
	refuse := func(prefix string, cause error) error {
		_ = o.persistJournal(ctx, j, StateRolledBack, prefix+cause.Error())
		if o.audit != nil {
			_, _ = o.audit.Log(context.WithoutCancel(ctx), opts.CorrelationID, "recovery.refused", opts.Actor, map[string]any{
				"op_id":                opID,
				"target_checkpoint_id": opts.CheckpointID,
				"approve":              opts.Approve,
				"skip_safety":          opts.SkipSafety,
				"cause":                cause.Error(),
			})
		}
		return cause
	}
	if !opts.OwnBaseline {
		if err := o.policy.CheckRecovery(ctx, rec, opts.Approve); err != nil {
			return nil, refuse(meta.PolicyRefusedPrefix, err)
		}
	}
	targets, err := o.liveTargets(ctx, man)
	if err != nil {
		return nil, refuse(meta.PolicyRefusedPrefix, err)
	}
	if !opts.OwnBaseline && !opts.Approve {
		pol, err := o.policy.Get(ctx)
		if err != nil {
			return nil, refuse("", err)
		}
		if len(pol.ImmutableGlobs) > 0 {
			diff, err := o.checkpoints.Diff(ctx, opts.CheckpointID, "working")
			if err != nil {
				return nil, refuse("", err)
			}
			if len(diff.ImmutableViolations) > 0 {
				return nil, refuse(meta.PolicyRefusedPrefix, immutableRefusal(diff.ImmutableViolations))
			}
		}
	}
	if err := o.checkFault(StateValidatingPolicy, opID); err != nil {
		return nil, err
	}

	// State 3: VERIFYING_SOURCE
	if err := o.persistJournal(ctx, j, StateVerifyingSource, ""); err != nil {
		return nil, err
	}
	verify := func() (*checkpoint.VerifyReport, error) {
		if opts.OwnBaseline {
			return o.checkpoints.VerifyOwnBaseline(ctx, opts.CheckpointID)
		}
		return o.checkpoints.Verify(ctx, opts.CheckpointID, opts.PubKeyPath)
	}
	if _, err := verify(); err != nil {
		return nil, refuse("source verification failed: ", err)
	}
	if err := o.checkFault(StateVerifyingSource, opID); err != nil {
		return nil, err
	}

	// State 4: SAFETY_CHECKPOINTED
	if !opts.SkipSafety {
		safetyRec, _, serr := o.checkpoints.Create(ctx, checkpoint.CreateOptions{
			Label:              "pre-recovery:" + opID,
			Tags:               map[string]string{"ure.safety": "true", "ure.op_id": opID},
			AllowCorruptSQLite: true,
			AllowMissing:       true,
			CorrelationID:      opts.CorrelationID,
			Actor:              opts.Actor,
		})
		if serr != nil {
			_ = o.persistJournal(ctx, j, StateRolledBack, "safety checkpoint failed: "+serr.Error())
			return nil, serr
		}
		j.PreRecoveryCheckpointID = safetyRec.ID
		report.PreRecoveryCheckpointID = safetyRec.ID
	}
	if err := o.persistJournal(ctx, j, StateSafetyCheckpointed, ""); err != nil {
		return nil, err
	}
	if err := o.checkFault(StateSafetyCheckpointed, opID); err != nil {
		return nil, err
	}

	// State 5: STAGING_ARTIFACTS
	if err := o.persistJournal(ctx, j, StateStagingArtifacts, ""); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(artifactsDir, 0o700); err != nil {
		return nil, uerr.IO("create staging artifacts dir", err)
	}
	if err := os.MkdirAll(rollbackDir, 0o700); err != nil {
		return nil, uerr.IO("create staging rollback dir", err)
	}

	type stagedPlan struct {
		resID      string
		resKind    string
		rootPath   string
		file       checkpoint.FileEntry
		stagedPath string
		targetPath string
		resDSN     string
	}
	var plans []stagedPlan
	fileIdx := 0
	for _, rm := range man.Resources {
		live := targets[rm.ID]
		resRoot, resDSN := live.Root, live.DSN
		storageRel := ""
		if rm.Kind == "directory" {
			storageRel, _ = resource.RelInside(resRoot, o.layout.Root)
		}

		for _, fe := range rm.Files {
			targetPath := resRoot
			if rm.Kind == "directory" {
				// Only the lexical path is fixed here. A symlink planted on the way to it is an extra file
				// that the swap removes first; ResolveConfined is enforced right before each write.
				rel, nerr := resource.NormalizeRelPath(fe.RelPath)
				if nerr != nil {
					_ = os.RemoveAll(stageDir)
					_ = o.persistJournal(ctx, j, StateRolledBack, nerr.Error())
					return nil, nerr
				}
				if storageRel != "" && (rel == storageRel || strings.HasPrefix(normalizePathKey(rel), normalizePathKey(storageRel)+string(filepath.Separator))) {
					continue // never overwrite the workspace that is running this recovery
				}
				targetPath = filepath.Join(resRoot, filepath.FromSlash(rel))
			}

			if fe.IsSymlink {
				if verr := resource.ValidateSymlinkTarget(resRoot, fe.RelPath, fe.SymlinkTarget); verr != nil {
					_ = os.RemoveAll(stageDir)
					_ = o.persistJournal(ctx, j, StateRolledBack, verr.Error())
					return nil, verr
				}
				plans = append(plans, stagedPlan{
					resID:      rm.ID,
					resKind:    rm.Kind,
					rootPath:   resRoot,
					file:       fe,
					targetPath: targetPath,
					resDSN:     resDSN,
				})
				continue
			}

			stagedPath := filepath.Join(artifactsDir, fmt.Sprintf("f-%06d.bin", fileIdx))
			fileIdx++
			if err := o.assembleFileFromCAS(ctx, fe, stagedPath); err != nil {
				_ = os.RemoveAll(stageDir)
				_ = o.persistJournal(ctx, j, StateRolledBack, "staging failed: "+err.Error())
				return nil, err
			}
			plans = append(plans, stagedPlan{
				resID:      rm.ID,
				resKind:    rm.Kind,
				rootPath:   resRoot,
				file:       fe,
				stagedPath: stagedPath,
				targetPath: targetPath,
				resDSN:     resDSN,
			})
		}
	}
	if err := o.checkFault(StateStagingArtifacts, opID); err != nil {
		return nil, err
	}

	// State 6: VERIFYING_STAGED
	if err := o.persistJournal(ctx, j, StateVerifyingStaged, ""); err != nil {
		return nil, err
	}
	for _, p := range plans {
		if p.file.IsSymlink {
			continue
		}
		if err := verifyFileDigest(man.HashAlgo, p.stagedPath, p.file.ContentDigest, p.file.Size); err != nil {
			_ = os.RemoveAll(stageDir)
			_ = o.persistJournal(ctx, j, StateRolledBack, "staged verification failed: "+err.Error())
			return nil, err
		}
		if p.resKind == "sqlite" {
			ok, _, detail, serr := resource.VerifySQLite(ctx, p.stagedPath)
			if serr != nil || !ok {
				_ = os.RemoveAll(stageDir)
				msg := fmt.Sprintf("staged sqlite integrity check failed for %s: %s %v", p.resID, detail, serr)
				_ = o.persistJournal(ctx, j, StateRolledBack, msg)
				return nil, uerr.Integrity(msg, serr)
			}
		}
	}
	if err := o.checkFault(StateVerifyingStaged, opID); err != nil {
		return nil, err
	}

	// State 7: PRE_COMMIT_BARRIER
	// Identify extra files in directory resources that must be removed to restore exact checkpoint state.
	expectedByTarget := make(map[string]bool, len(plans))
	for _, p := range plans {
		expectedByTarget[normalizePathKey(p.targetPath)] = true
	}
	var deletions []SwappedEntry
	for _, rm := range man.Resources {
		if rm.Kind != "directory" {
			continue
		}
		res := targets[rm.ID].Resource
		if _, lerr := os.Lstat(res.Path); errors.Is(lerr, os.ErrNotExist) {
			continue // the whole root was deleted, so there is nothing extra in it
		}
		_, curFiles, serr := resource.ScanResource(res, resource.SymlinkAny, o.layout.Root)
		if serr != nil {
			_ = os.RemoveAll(stageDir)
			_ = o.persistJournal(ctx, j, StateRolledBack, "scan live resource failed: "+serr.Error())
			return nil, serr
		}
		for _, sf := range curFiles {
			if !expectedByTarget[normalizePathKey(sf.AbsPath)] {
				deletions = append(deletions, SwappedEntry{
					ResourceID: rm.ID,
					TargetPath: sf.AbsPath,
					Action:     "delete",
				})
			}
		}
	}
	if err := o.persistJournal(ctx, j, StatePreCommitBarrier, ""); err != nil {
		return nil, err
	}
	if err := o.checkFault(StatePreCommitBarrier, opID); err != nil {
		return nil, err
	}

	// State 8: ATOMIC_SWAPPING
	if err := ctx.Err(); err != nil {
		_ = os.RemoveAll(stageDir)
		_ = o.persistJournal(ctx, j, StateRolledBack, "cancelled before swap")
		return nil, uerr.Internal("recovery cancelled before any live file changed", err)
	}
	// From here on live data changes, so the attempt itself must be on record.
	if o.audit != nil {
		if _, err := o.audit.Log(ctx, opts.CorrelationID, "recovery.start", opts.Actor, map[string]any{
			"op_id":                opID,
			"target_checkpoint_id": opts.CheckpointID,
			"safety_checkpoint_id": j.PreRecoveryCheckpointID,
			"approve":              opts.Approve,
			"skip_safety":          opts.SkipSafety,
		}); err != nil {
			_ = os.RemoveAll(stageDir)
			_ = o.persistJournal(ctx, j, StateRolledBack, "audit entry could not be written: "+err.Error())
			return nil, err
		}
	}
	if err := o.persistJournal(ctx, j, StateAtomicSwapping, ""); err != nil {
		return nil, err
	}
	backupIdx := 0
	nextBackup := func() string {
		p := filepath.Join(rollbackDir, fmt.Sprintf("rb-%06d.bak", backupIdx))
		backupIdx++
		return p
	}
	// intend persists what is about to change, with every backup already on disk, BEFORE any of it does.
	intend := func(entries []SwappedEntry) error {
		if len(entries) == 0 {
			return nil
		}
		j.SwappedFiles = append(j.SwappedFiles, entries...)
		return o.persistJournal(ctx, j, StateAtomicSwapping, "")
	}
	cancelled := func() error {
		if err := ctx.Err(); err != nil {
			return uerr.Internal("recovery cancelled during swap", err)
		}
		return nil
	}

	swapErr := func() error {
		// Extra files go first: one of them may occupy a path that a restored file needs as a
		// directory, or live inside a directory that a restored file replaces. SQLite sidecars belong
		// to the old database and must not be replayed onto the restored one.
		extra := len(deletions)
		for _, p := range plans {
			if p.resKind == "sqlite" {
				for _, suffix := range sqliteSidecars {
					deletions = append(deletions, SwappedEntry{ResourceID: p.resID, TargetPath: p.targetPath + suffix, Action: "delete"})
				}
			}
		}
		var removals []SwappedEntry
		for i, e := range deletions {
			if err := cancelled(); err != nil {
				return err
			}
			if err := captureForRollback(&e, nextBackup()); err != nil {
				return err
			}
			if e.ExistedBefore {
				removals = append(removals, e)
				if i < extra {
					report.FilesDeleted++
				}
			}
		}
		if err := intend(removals); err != nil {
			return err
		}
		for _, e := range removals {
			if err := cancelled(); err != nil {
				return err
			}
			if err := removeFile(e.TargetPath); err != nil {
				return err
			}
		}

		// The last component is always replaced, never followed, so only its parents must be confined.
		confined := func(p stagedPlan) error {
			parent := path.Dir(p.file.RelPath)
			if p.resKind != "directory" || parent == "." {
				return nil
			}
			_, err := resource.ResolveConfined(p.rootPath, parent, o.cfg.SymlinkPolicy)
			return err
		}
		installs := make([]SwappedEntry, 0, len(plans))
		for _, p := range plans {
			if err := cancelled(); err != nil {
				return err
			}
			entry := SwappedEntry{ResourceID: p.resID, ResourceKind: p.resKind, TargetPath: p.targetPath}
			if p.resKind == "postgres" {
				entry.BackupPath, entry.Action, entry.ExistedBefore = nextBackup(), "postgres", true
				if _, err := resource.SnapshotPostgres(ctx, p.resDSN, entry.BackupPath); err != nil {
					return err
				}
			} else {
				if err := confined(p); err != nil {
					return err
				}
				entry.CreatedDirs = missingParents(p.targetPath)
				if err := captureForRollback(&entry, nextBackup()); err != nil {
					return err
				}
				if entry.WasDir {
					var err error
					if entry.RemovedDirs, err = emptySubdirs(p.targetPath); err != nil {
						return err
					}
				}
			}
			installs = append(installs, entry)
		}
		if err := intend(installs); err != nil {
			return err
		}
		for i, p := range plans {
			if err := cancelled(); err != nil {
				return err
			}
			if p.resKind == "postgres" {
				if err := resource.RestorePostgres(ctx, p.resDSN, p.stagedPath); err != nil {
					return err
				}
			} else {
				if err := confined(p); err != nil {
					return err
				}
				if installs[i].WasDir {
					// Only succeeds when empty; excluded files inside are never deleted silently.
					dirs := append([]string{p.targetPath}, installs[i].RemovedDirs...)
					for d := len(dirs) - 1; d >= 0; d-- {
						if err := os.Remove(dirs[d]); err != nil {
							return uerr.IO("directory occupies the path of a restored file "+p.targetPath, err)
						}
					}
				}
				if p.file.IsSymlink {
					if err := installSymlink(p.targetPath, p.file.SymlinkTarget); err != nil {
						return err
					}
				} else if err := atomicInstallFile(p.stagedPath, p.targetPath, opID, os.FileMode(p.file.Mode), p.file.ModTimeNano); err != nil {
					return err
				}
			}
			report.FilesRestored++

			// Allow fault injection midway through swap (after at least one live file changed!).
			if err := o.checkFault(StateAtomicSwapping, opID); err != nil {
				return err
			}
		}
		for i := range j.SwappedFiles {
			j.SwappedFiles[i].Applied = true // written with the next state change
		}
		return nil
	}()

	// undo reverts the swap and records the true outcome. Backups are only discarded after a clean rollback.
	undo := func(event string, cause error) error {
		rbErr := o.rollbackJournal(ctx, j, nil)
		report.DurationMS = time.Since(start).Milliseconds()
		if rbErr != nil {
			report.State = StateQuarantined
		} else {
			_ = os.RemoveAll(stageDir)
			report.State = StateRolledBack
			report.RolledBack = true
		}
		if o.audit != nil {
			_, _ = o.audit.Log(context.WithoutCancel(ctx), opts.CorrelationID, event, opts.Actor, map[string]any{
				"op_id":                opID,
				"target_checkpoint_id": opts.CheckpointID,
				"safety_checkpoint_id": j.PreRecoveryCheckpointID,
				"health_results":       j.HealthResults,
				"state":                string(report.State),
				"cause":                cause.Error(),
			})
		}
		return rbErr
	}

	if swapErr != nil {
		// If a fault was explicitly injected simulating SIGKILL, return immediately leaving torn journal!
		if o.faultInjector != nil && strings.Contains(swapErr.Error(), "injected fault") {
			return nil, swapErr
		}
		if rbErr := undo("recovery.swap_rollback", swapErr); rbErr != nil {
			return report, uerr.Internal(fmt.Sprintf("recovery failed and rollback is incomplete (%v); backups kept in %s, fix the cause and run 'ure doctor --heal'", rbErr, stageDir), swapErr)
		}
		return report, swapErr
	}

	// State 9: PROBING_HEALTH
	if err := o.persistJournal(ctx, j, StateProbingHealth, ""); err != nil {
		_ = undo("recovery.swap_rollback", err)
		return report, err
	}
	if len(opts.HealthProbes) > 0 {
		hResults, allOK := o.health.RunAll(ctx, opts.HealthProbes)
		j.HealthResults = hResults
		report.HealthResults = hResults
		if !allOK {
			// Automatic rollback on post-recovery health probe failure!
			if rbErr := undo("recovery.health_rollback", errors.New("post-recovery health probe failed")); rbErr != nil {
				return report, uerr.HealthCheckFailed(fmt.Sprintf("post-recovery health failed and rollback is incomplete (%v); backups kept in %s, run 'ure doctor --heal'", rbErr, stageDir))
			}
			return report, uerr.HealthCheckFailed("post-recovery health probe failed; automatically rolled back to pre-recovery state")
		}
	}
	if err := o.checkFault(StateProbingHealth, opID); err != nil {
		return nil, err
	}

	// State 10: COMMITTED. The decision must be durable before the rollback backups are discarded,
	// otherwise a crash in between would make doctor roll back a swap it has no backups for.
	if err := o.persistJournal(ctx, j, StateCommitted, ""); err != nil {
		_ = undo("recovery.swap_rollback", err)
		return report, err
	}
	_ = os.RemoveAll(stageDir)
	report.State = StateCommitted
	report.DurationMS = time.Since(start).Milliseconds()
	if o.audit != nil {
		_, _ = o.audit.Log(context.WithoutCancel(ctx), opts.CorrelationID, "recovery.commit", opts.Actor, map[string]any{
			"op_id":                opID,
			"target_checkpoint_id": opts.CheckpointID,
			"safety_checkpoint_id": j.PreRecoveryCheckpointID,
			"files_restored":       report.FilesRestored,
			"files_deleted":        report.FilesDeleted,
			"approve":              opts.Approve,
			"skip_safety":          opts.SkipSafety,
			"duration_ms":          report.DurationMS,
		})
	}
	return report, nil
}

// rollbackJournal reverts all swapped files in reverse order using backup copies. It ignores
// cancellation of ctx, never discards backups, and is safe to repeat after a partial failure. Resources
// that a later recovery rewrote, listed in superseded, are left alone.
func (o *Orchestrator) rollbackJournal(ctx context.Context, j *Journal, superseded map[string]string) error {
	ctx = context.WithoutCancel(ctx)
	quarantine := func(err error) error {
		_ = o.persistJournal(ctx, j, StateQuarantined, "rollback incomplete: "+err.Error())
		return err
	}
	// Check every backup before touching anything, so a lost backup cannot cause a half rollback.
	for _, sf := range j.SwappedFiles {
		if superseded[sf.ResourceID] != "" {
			continue
		}
		if err := o.checkEntry(ctx, j.OpID, sf); err != nil {
			return quarantine(err)
		}
		if !sf.ExistedBefore || sf.WasDir || sf.LinkTarget != "" {
			continue
		}
		if _, err := os.Stat(sf.BackupPath); err != nil {
			hint := ""
			if j.PreRecoveryCheckpointID != "" {
				hint = "; restore it with 'ure recovery execute " + j.PreRecoveryCheckpointID + "'"
			}
			return quarantine(uerr.Integrity("rollback backup missing for "+sf.TargetPath+hint, err))
		}
	}
	// Restoring live data matters more than recording that we started, so a journal error is not fatal here.
	_ = o.persistJournal(ctx, j, StateRollingBack, j.Error)

	var firstErr error
	for i := len(j.SwappedFiles) - 1; i >= 0; i-- {
		if superseded[j.SwappedFiles[i].ResourceID] != "" {
			continue
		}
		if err := o.revertEntry(ctx, j.OpID, j.SwappedFiles[i]); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return quarantine(firstErr)
	}
	if len(superseded) > 0 {
		return nil // the caller records which part was left alone
	}
	return o.persistJournal(ctx, j, StateRolledBack, "rolled back cleanly")
}

// checkEntry accepts only journal entries that this operation can have written: targets that belong to
// the registered resource and backups in the operation's own staging directory.
func (o *Orchestrator) checkEntry(ctx context.Context, opID string, sf SwappedEntry) error {
	res, err := o.store.GetResource(ctx, sf.ResourceID)
	if err != nil {
		return uerr.Wrap(uerr.CodeFor(err), uerr.ExitCodeFor(err), "resource "+sf.ResourceID+" must be registered to roll back its files", err)
	}
	if sf.BackupPath != "" && !resource.IsWithinRoot(o.layout.OpStagingDir(opID), sf.BackupPath) {
		return uerr.Integrity("journal names a backup outside its staging directory: "+sf.BackupPath, nil)
	}
	if res.Kind == "postgres" {
		if sf.Action != "postgres" {
			return uerr.Integrity("journal entry does not match resource "+res.ID, nil)
		}
		return nil
	}
	root, err := resource.LiveTarget(*res)
	if err != nil {
		return err
	}
	inside := func(p string) bool {
		if res.Kind == "directory" {
			return resource.IsWithinRoot(root, p)
		}
		ok := resource.SamePath(p, root)
		for _, suffix := range sqliteSidecars {
			ok = ok || (res.Kind == "sqlite" && resource.SamePath(p, root+suffix))
		}
		return ok
	}
	ok := sf.Action != "postgres" && inside(sf.TargetPath)
	for _, d := range sf.RemovedDirs {
		ok = ok && inside(d)
	}
	for _, d := range sf.CreatedDirs {
		ok = ok && (inside(d) || resource.IsWithinRoot(d, root)) // it may be a parent of the root itself
	}
	if !ok {
		return uerr.Integrity("journal names a path outside resource "+res.ID+": "+sf.TargetPath, nil)
	}
	return nil
}

// isOriginal reports whether the live file still is what the backup holds.
func isOriginal(sf SwappedEntry) bool {
	live, err := os.Lstat(sf.TargetPath)
	if err != nil || !live.Mode().IsRegular() || uint32(live.Mode().Perm()) != sf.Mode || live.ModTime().UnixNano() != sf.ModTimeNano {
		return false
	}
	a, err := fileSHA256(sf.TargetPath)
	if err != nil {
		return false
	}
	b, err := fileSHA256(sf.BackupPath)
	return err == nil && a == b
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h, err := crypto.NewHasher("sha256")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func (o *Orchestrator) revertEntry(ctx context.Context, opID string, sf SwappedEntry) error {
	if sf.Action == "postgres" {
		res, err := o.store.GetResource(ctx, sf.ResourceID)
		if err != nil {
			return err
		}
		return resource.RestorePostgres(ctx, res.DSN, sf.BackupPath)
	}
	// A crash during installation can leave a partial temporary file next to the target.
	_ = os.Remove(installTempPath(sf.TargetPath, opID))

	if sf.ResourceKind == "sqlite" {
		// Sidecars present now were written against the restored database. The original ones,
		// if any, have their own journal entries and are put back after this one.
		for _, suffix := range sqliteSidecars {
			if err := removeFile(sf.TargetPath + suffix); err != nil {
				return err
			}
		}
	}
	if !sf.ExistedBefore || sf.WasDir {
		if info, err := os.Lstat(sf.TargetPath); err != nil || !info.IsDir() {
			if err := removeFile(sf.TargetPath); err != nil {
				return err
			}
		}
		if sf.WasDir {
			if err := os.MkdirAll(sf.TargetPath, 0o755); err != nil {
				return uerr.IO("restore directory "+sf.TargetPath, err)
			}
			for _, d := range sf.RemovedDirs {
				if err := os.MkdirAll(d, 0o755); err != nil {
					return uerr.IO("restore directory "+d, err)
				}
			}
		}
		for _, d := range sf.CreatedDirs {
			_ = os.Remove(d) // deepest first; fails harmlessly when something else uses it
		}
		return nil
	}
	if info, err := os.Lstat(sf.TargetPath); err == nil && info.IsDir() {
		if err := os.Remove(sf.TargetPath); err != nil {
			return uerr.IO("directory blocks rollback of "+sf.TargetPath, err)
		}
	}
	if sf.LinkTarget != "" {
		return installSymlink(sf.TargetPath, sf.LinkTarget)
	}
	if isOriginal(sf) {
		return nil // the crash or error came before this file was replaced
	}
	return atomicInstallFile(sf.BackupPath, sf.TargetPath, opID, os.FileMode(sf.Mode), sf.ModTimeNano)
}

// supersededBy maps the resources of j that a later committed recovery rewrote to that recovery.
// Rolling them back after that would destroy newer, deliberately restored data.
func supersededBy(j *Journal, all []*Journal) map[string]string {
	touched := make(map[string]bool)
	for _, sf := range j.SwappedFiles {
		touched[sf.ResourceID] = true
	}
	out := make(map[string]string)
	for _, c := range all {
		if c.State != StateCommitted || !c.startedAt().After(j.startedAt()) {
			continue
		}
		for _, sf := range c.SwappedFiles {
			if touched[sf.ResourceID] && out[sf.ResourceID] == "" {
				out[sf.ResourceID] = c.OpID
			}
		}
	}
	return out
}

func (j *Journal) startedAt() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, j.StartedAt)
	return t
}

// Doctor inspects WAIJ journals and staging directories for interrupted or quarantined operations.
// When heal=true, reconciles torn swaps via rollback and cleans abandoned staging workspaces.
// Backups are kept whenever a rollback cannot be completed, so heal can be repeated.
func (o *Orchestrator) Doctor(ctx context.Context, heal bool, corrID, actor string) (*DoctorReport, error) {
	report := &DoctorReport{
		Healthy:  true,
		Healed:   heal,
		Findings: []DoctorFinding{},
	}

	entries, err := os.ReadDir(o.layout.JournalDir())
	if err != nil && !os.IsNotExist(err) {
		return nil, uerr.IO("read journal dir", err)
	}
	unresolved := 0
	keepStaging := make(map[string]bool)
	var journals []*Journal
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".json") {
			continue
		}
		opID := strings.TrimSuffix(de.Name(), ".json")
		j := &Journal{}
		raw, jerr := os.ReadFile(filepath.Join(o.layout.JournalDir(), de.Name()))
		if jerr == nil {
			jerr = json.Unmarshal(raw, j)
		}
		if jerr == nil && j.OpID != opID {
			jerr = fmt.Errorf("op_id %q does not match file name", j.OpID)
		}
		if jerr != nil {
			unresolved++
			keepStaging[opID] = true // may hold the only backups of live files
			report.Findings = append(report.Findings, DoctorFinding{
				OpID:    opID,
				Kind:    "corrupt_journal",
				Details: "unreadable journal: " + jerr.Error(),
			})
			continue
		}
		journals = append(journals, j)
	}

	// Newest first: each rollback returns to the state its recovery found, which an older unfinished
	// recovery may have left behind.
	sort.SliceStable(journals, func(a, b int) bool { return journals[a].startedAt().After(journals[b].startedAt()) })
	for _, j := range journals {
		if j.State == StateCommitted || j.State == StateRolledBack {
			continue // staging left behind by a crash after the decision is cleaned up below
		}
		keepStaging[j.OpID] = true
		if j.SupersededBy != "" || (j.State == StateQuarantined && len(j.SwappedFiles) == 0) {
			continue
		}
		finding := DoctorFinding{
			OpID:    j.OpID,
			State:   j.State,
			Kind:    "torn_journal",
			Details: fmt.Sprintf("interrupted operation in state %s (target=%s, safety=%s)", j.State, j.TargetCheckpointID, j.PreRecoveryCheckpointID),
		}
		if j.State == StateQuarantined {
			finding.Kind = "quarantined"
			finding.Details = fmt.Sprintf("rollback did not complete: %s (target=%s, safety=%s)", j.Error, j.TargetCheckpointID, j.PreRecoveryCheckpointID)
		}
		resolved := false
		if heal {
			stageDir := o.layout.OpStagingDir(j.OpID)
			if len(j.SwappedFiles) > 0 {
				later := supersededBy(j, journals)
				if rbErr := o.rollbackJournal(ctx, j, later); rbErr != nil {
					finding.ActionTaken = "rollback_failed: " + rbErr.Error()
				} else if len(later) > 0 {
					var parts []string
					for res, op := range later {
						parts = append(parts, res+" by "+op)
						j.SupersededBy = op
					}
					sort.Strings(parts)
					what := strings.Join(parts, ", ")
					if perr := o.persistJournal(ctx, j, StateQuarantined, "superseded by a later recovery: "+what); perr != nil {
						finding.ActionTaken = "rollback_failed: " + perr.Error()
					} else {
						finding.ActionTaken = "superseded (" + what + "); everything else rolled back, backups kept in " + stageDir
						resolved = true
					}
				} else {
					finding.ActionTaken = "rolled_back_to_pre_recovery_state"
					_ = os.RemoveAll(stageDir)
					resolved = true
				}
			} else if perr := o.persistJournal(ctx, j, StateRolledBack, "healed by doctor: aborted pre-swap"); perr != nil {
				finding.ActionTaken = "rollback_failed: " + perr.Error()
			} else {
				// Interrupted strictly before live mutations began: safe to discard staging.
				finding.ActionTaken = "cleaned_staging_marked_rolled_back"
				_ = os.RemoveAll(stageDir)
				resolved = true
			}
			if o.audit != nil {
				_, _ = o.audit.Log(ctx, corrID, "doctor.heal", actor, map[string]any{
					"op_id":        j.OpID,
					"prior_state":  finding.State,
					"action_taken": finding.ActionTaken,
				})
			}
		}
		if !resolved {
			unresolved++
		}
		report.Findings = append(report.Findings, finding)
	}

	// Staging of finished operations, directories without a journal, and leftover snapshot files.
	stEntries, serr := os.ReadDir(o.layout.StagingDir())
	if serr != nil && !os.IsNotExist(serr) {
		return nil, uerr.IO("read staging dir", serr)
	}
	for _, de := range stEntries {
		name := de.Name()
		if keepStaging[name] {
			continue
		}
		f := DoctorFinding{
			OpID:    name,
			Kind:    "orphan_staging",
			Details: "leftover staging data that no unfinished operation needs",
		}
		if heal {
			if rerr := os.RemoveAll(filepath.Join(o.layout.StagingDir(), name)); rerr != nil {
				f.ActionTaken = "remove_failed: " + rerr.Error()
				unresolved++
			} else {
				f.ActionTaken = "removed_orphan_staging"
			}
		} else {
			unresolved++
		}
		report.Findings = append(report.Findings, f)
	}
	report.Healthy = unresolved == 0
	return report, nil
}

// Rehearse restores a checkpoint into an isolated temporary sandbox directory, verifies every byte,
// runs SQLite integrity checks & health probes, measures empirical RTO and throughput, computes
// a SHA-256 certificate hash, and tears down the sandbox (unless KeepSandbox is true).
func (o *Orchestrator) Rehearse(ctx context.Context, opts RehearseOptions) (*RehearseReport, error) {
	start := time.Now()
	_, man, err := o.loadTarget(ctx, opts.CheckpointID)
	if err != nil {
		return nil, err
	}
	// A rehearsal is evidence that a real recovery would work, so it applies the same source checks.
	if _, err := o.checkpoints.Verify(ctx, opts.CheckpointID, opts.PubKeyPath); err != nil {
		return nil, err
	}
	sandbox, err := os.MkdirTemp("", "ure-rehearsal-*")
	if err != nil {
		return nil, uerr.IO("create rehearsal sandbox", err)
	}

	report := &RehearseReport{
		CheckpointID: opts.CheckpointID,
		Success:      true,
		SandboxPath:  sandbox,
	}
	defer func() {
		if !opts.KeepSandbox {
			_ = os.RemoveAll(sandbox)
			report.SandboxCleaned = true
			report.SandboxPath = ""
		}
	}()

	var totalBytes int64
	var verifiedFiles int
	var sqliteChecks int

	for _, rm := range man.Resources {
		resDir := filepath.Join(sandbox, rm.ID)
		if err := os.MkdirAll(resDir, 0o700); err != nil {
			report.Success = false
			report.Errors = append(report.Errors, err.Error())
			continue
		}
		for _, fe := range rm.Files {
			if fe.IsSymlink {
				verifiedFiles++
				continue
			}
			dst, perr := resource.ResolveConfined(resDir, fe.RelPath, o.cfg.SymlinkPolicy)
			if perr != nil {
				report.Success = false
				report.Errors = append(report.Errors, perr.Error())
				continue
			}
			if err := o.assembleFileFromCAS(ctx, fe, dst); err != nil {
				report.Success = false
				report.Errors = append(report.Errors, err.Error())
				continue
			}
			if err := verifyFileDigest(man.HashAlgo, dst, fe.ContentDigest, fe.Size); err != nil {
				report.Success = false
				report.Errors = append(report.Errors, err.Error())
				continue
			}
			if rm.Kind == "sqlite" {
				ok, _, detail, verr := resource.VerifySQLite(ctx, dst)
				sqliteChecks++
				if verr != nil || !ok {
					report.Success = false
					report.Errors = append(report.Errors, fmt.Sprintf("sqlite check failed for %s: %s %v", rm.ID, detail, verr))
					continue
				}
			}
			totalBytes += fe.Size
			verifiedFiles++
		}
	}

	if len(opts.HealthProbes) > 0 {
		hRes, ok := o.health.RunAll(ctx, sandboxProbes(opts.HealthProbes, man, sandbox))
		report.HealthResults = hRes
		if !ok {
			report.Success = false
			report.Errors = append(report.Errors, "one or more rehearsal health probes failed")
		}
	}

	elapsed := time.Since(start)
	ms := elapsed.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	report.VerifiedFiles = verifiedFiles
	report.SQLiteChecks = sqliteChecks
	report.TotalBytes = totalBytes
	report.MeasuredRTOMS = elapsed.Milliseconds()
	mbps := (float64(totalBytes) / (1024 * 1024)) / (float64(ms) / 1000.0)
	report.ThroughputMBPS = math.Round(mbps*100) / 100

	certPayload := struct {
		CheckpointID  string `json:"checkpoint_id"`
		MerkleRoot    string `json:"merkle_root"`
		Success       bool   `json:"success"`
		VerifiedFiles int    `json:"verified_files"`
		SQLiteChecks  int    `json:"sqlite_checks"`
		TotalBytes    int64  `json:"total_bytes"`
		MeasuredRTOMS int64  `json:"measured_rto_ms"`
		Timestamp     string `json:"timestamp"`
	}{
		CheckpointID:  opts.CheckpointID,
		MerkleRoot:    man.MerkleRoot,
		Success:       report.Success,
		VerifiedFiles: report.VerifiedFiles,
		SQLiteChecks:  report.SQLiteChecks,
		TotalBytes:    report.TotalBytes,
		MeasuredRTOMS: report.MeasuredRTOMS,
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
	}
	rawCert, _ := json.Marshal(certPayload)
	report.Passed = report.Success
	report.CertificateHash = "sha256:" + crypto.SHA256Hex(rawCert)

	if !report.Success {
		return report, uerr.Integrity("recovery rehearsal failed: "+strings.Join(report.Errors, "; "), nil)
	}
	return report, nil
}

// sandboxProbes points file-based probes that target a live resource at its rehearsed copy.
// Network probes and paths outside the checkpoint are left as given.
func sandboxProbes(probes []health.Probe, man *checkpoint.Manifest, sandbox string) []health.Probe {
	out := append([]health.Probe(nil), probes...)
	for i, p := range out {
		if p.Kind != "sqlite" && p.Kind != "file_hash" {
			continue
		}
		target, err := resource.CanonicalizeRoot(p.Target)
		if err != nil {
			continue
		}
		for _, rm := range man.Resources {
			root := rm.RootPath
			if rm.Kind == "sqlite" {
				root = filepath.Dir(root)
			}
			if canon, err := resource.CanonicalizeRoot(root); err == nil {
				root = canon
			}
			for _, fe := range rm.Files {
				if normalizePathKey(filepath.Join(root, filepath.FromSlash(fe.RelPath))) == normalizePathKey(target) {
					out[i].Target = filepath.Join(sandbox, rm.ID, filepath.FromSlash(fe.RelPath))
				}
			}
		}
	}
	return out
}

func (o *Orchestrator) assembleFileFromCAS(ctx context.Context, fe checkpoint.FileEntry, dstPath string) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return uerr.IO("mkdir "+filepath.Dir(dstPath), err)
	}
	chunks := make([]checkpoint.ChunkRef, len(fe.Chunks))
	copy(chunks, fe.Chunks)
	sort.Slice(chunks, func(i, j int) bool { return chunks[i].Index < chunks[j].Index })

	out, err := os.Create(dstPath)
	if err != nil {
		return uerr.IO("create staged file "+dstPath, err)
	}
	for _, ch := range chunks {
		data, gerr := o.cas.GetChunk(ctx, ch.Digest)
		if gerr != nil {
			_ = out.Close()
			_ = os.Remove(dstPath)
			return gerr
		}
		if _, werr := out.Write(data); werr != nil {
			_ = out.Close()
			_ = os.Remove(dstPath)
			return uerr.IO("write staged file "+dstPath, werr)
		}
	}
	// No fsync: staged files are verified before use, copied durably on installation, and worthless after a crash.
	return out.Close()
}

func verifyFileDigest(algo, path, expectedDigest string, expectedSize int64) error {
	f, err := os.Open(path)
	if err != nil {
		return uerr.IO("open staged file "+path, err)
	}
	defer f.Close()
	h, err := crypto.NewHasher(algo)
	if err != nil {
		return err
	}
	n, err := io.Copy(h, f)
	if err != nil {
		return uerr.IO("hash staged file "+path, err)
	}
	if n != expectedSize {
		return uerr.Integrity(fmt.Sprintf("size mismatch for %s: got %d, want %d", path, n, expectedSize), nil)
	}
	actual := fmt.Sprintf("%s:%x", algo, h.Sum(nil))
	if actual != expectedDigest {
		return uerr.Integrity(fmt.Sprintf("digest mismatch for %s: got %s, want %s", path, actual, expectedDigest), nil)
	}
	return nil
}

var sqliteSidecars = []string{"-wal", "-shm", "-journal"}

func installTempPath(dstPath, opID string) string {
	return filepath.Join(filepath.Dir(dstPath), fmt.Sprintf(".%s.ure-tmp-%s", filepath.Base(dstPath), opID))
}

// captureForRollback records what currently lives at e.TargetPath and, for regular files,
// copies it to backupPath. e.ExistedBefore stays false when the path is free.
func captureForRollback(e *SwappedEntry, backupPath string) error {
	info, err := os.Lstat(e.TargetPath)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		if e.Action == "" {
			e.Action = "create"
		}
		return nil
	}
	if err != nil {
		return uerr.IO("inspect live target "+e.TargetPath, err)
	}
	if e.Action == "" {
		e.Action = "replace"
	}
	e.ExistedBefore = true
	e.Mode = uint32(info.Mode().Perm())
	e.ModTimeNano = info.ModTime().UnixNano()
	switch {
	case info.IsDir():
		e.WasDir = true
		return nil
	case info.Mode()&os.ModeSymlink != 0:
		if e.LinkTarget, err = os.Readlink(e.TargetPath); err != nil {
			return uerr.IO("read live symlink "+e.TargetPath, err)
		}
		return nil
	case !info.Mode().IsRegular():
		return uerr.Policy("special file (pipe, socket, device or junction) occupies " + e.TargetPath + "; remove it first")
	}
	e.BackupPath = backupPath
	return copyFileSync(e.TargetPath, backupPath)
}

// missingParents lists the ancestor directories of path that do not exist yet, deepest first.
func missingParents(path string) []string {
	var out []string
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(dir); err == nil || dir == filepath.Dir(dir) {
			return out
		}
		out = append(out, dir)
	}
}

// emptySubdirs lists the directories below root, parents first. It refuses when anything else is there.
func emptySubdirs(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return uerr.IO("directory "+root+" must become a file, but holds "+p+", which is not part of the resource", nil)
		}
		if p != root {
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

// makeDirs creates the missing directories of dir with the owner of the directory above them.
func makeDirs(dir string) error {
	missing := missingParents(filepath.Join(dir, "x"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return uerr.IO("mkdir "+dir, err)
	}
	for i := len(missing) - 1; i >= 0; i-- {
		copyOwner(missing[i], filepath.Dir(missing[i]))
	}
	return nil
}

// removeFile deletes a file or symlink (never what the symlink points to). A missing path is fine.
func removeFile(path string) error {
	err := os.Remove(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		// Windows refuses to delete read-only files.
		if info, lerr := os.Lstat(path); lerr == nil && info.Mode().IsRegular() {
			_ = os.Chmod(path, 0o600)
			err = os.Remove(path)
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return uerr.IO("remove "+path, err)
	}
	return nil
}

func installSymlink(path, target string) error {
	if err := makeDirs(filepath.Dir(path)); err != nil {
		return err
	}
	if err := removeFile(path); err != nil {
		return err
	}
	if err := os.Symlink(filepath.FromSlash(target), path); err != nil {
		return uerr.IO("restore symlink "+path, err)
	}
	copyOwner(path, filepath.Dir(path))
	return nil
}

func atomicInstallFile(srcPath, dstPath, opID string, perm os.FileMode, modTimeNano int64) error {
	dir := filepath.Dir(dstPath)
	if err := makeDirs(dir); err != nil {
		return err
	}
	if perm == 0 {
		perm = 0o644
	}
	tmpPath := installTempPath(dstPath, opID)
	if err := copyFileSync(srcPath, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := os.Lstat(dstPath); err == nil {
		copyOwner(tmpPath, dstPath)
	} else {
		copyOwner(tmpPath, dir)
	}
	if modTimeNano > 0 {
		mt := time.Unix(0, modTimeNano)
		_ = os.Chtimes(tmpPath, mt, mt)
	}
	_ = os.Chmod(tmpPath, perm)
	err := os.Rename(tmpPath, dstPath)
	if err != nil {
		// Windows refuses to replace read-only files.
		if info, lerr := os.Lstat(dstPath); lerr == nil && info.Mode().IsRegular() {
			_ = os.Chmod(dstPath, 0o600)
			if err = os.Rename(tmpPath, dstPath); err != nil {
				_ = os.Chmod(dstPath, info.Mode().Perm())
			}
		}
	}
	if err != nil {
		_ = os.Remove(tmpPath)
		return uerr.IO(fmt.Sprintf("atomic rename %s -> %s", tmpPath, dstPath), err)
	}
	return nil
}

func copyFileSync(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return uerr.IO("open source "+src, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return uerr.IO("create dest "+dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return uerr.IO("copy to "+dst, err)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return uerr.IO("fsync "+dst, err)
	}
	return out.Close()
}

func normalizePathKey(p string) string {
	clean := filepath.Clean(p)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(clean) // default file systems are case-insensitive
	}
	return clean
}
