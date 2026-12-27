package recovery

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
	Action        string `json:"action"` // replace, create, delete
	ExistedBefore bool   `json:"existed_before"`
	Applied       bool   `json:"applied"`
	Mode          uint32 `json:"mode,omitempty"`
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
	CheckpointID  string
	Approve       bool
	SkipSafety    bool
	HealthProbes  []health.Probe
	PubKeyPath    string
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
	diff, err := o.checkpoints.Diff(ctx, checkpointID, "working")
	if err != nil {
		return nil, err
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

func (o *Orchestrator) loadTarget(ctx context.Context, checkpointID string) (*meta.CheckpointRecord, *checkpoint.Manifest, error) {
	rec, err := o.store.GetCheckpoint(ctx, checkpointID)
	if err != nil {
		return nil, nil, err
	}
	man, _, err := checkpoint.ReadManifest(rec.ManifestPath)
	if err != nil {
		return nil, nil, err
	}
	return rec, man, nil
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
	if err := o.store.UpsertOperation(ctx, op); err != nil {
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
		_ = o.persistJournal(ctx, j, StateQuarantined, err.Error())
		return nil, err
	}
	if err := o.policy.CheckRecovery(ctx, rec, opts.Approve); err != nil {
		_ = o.persistJournal(ctx, j, StateRolledBack, err.Error())
		return nil, err
	}
	if err := o.checkFault(StateValidatingPolicy, opID); err != nil {
		return nil, err
	}

	// State 3: VERIFYING_SOURCE
	if err := o.persistJournal(ctx, j, StateVerifyingSource, ""); err != nil {
		return nil, err
	}
	if _, err := o.checkpoints.Verify(ctx, opts.CheckpointID, opts.PubKeyPath); err != nil {
		_ = o.persistJournal(ctx, j, StateRolledBack, "source verification failed: "+err.Error())
		return nil, err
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
	currentResMap := make(map[string]meta.Resource)
	if regRes, rerr := o.store.ListResources(ctx); rerr == nil {
		for _, r := range regRes {
			currentResMap[r.ID] = r
		}
	}

	fileIdx := 0
	for _, rm := range man.Resources {
		resRoot := rm.RootPath
		resDSN := ""
		if cur, ok := currentResMap[rm.ID]; ok {
			resDSN = cur.DSN
			if rm.Kind == "directory" || rm.Kind == "sqlite" || rm.Kind == "postgres" {
				resRoot = cur.Path
			} else if cur.Path != "" {
				resRoot = filepath.Dir(cur.Path)
			}
		}

		for _, fe := range rm.Files {
			// Strict path confinement check even on manifests!
			if _, nerr := resource.NormalizeRelPath(fe.RelPath); nerr != nil {
				_ = os.RemoveAll(stageDir)
				_ = o.persistJournal(ctx, j, StateRolledBack, nerr.Error())
				return nil, nerr
			}

			var targetPath string
			if rm.Kind == "sqlite" {
				targetPath = resRoot
			} else if rm.Kind == "postgres" {
				targetPath = resRoot
			} else {
				var perr error
				targetPath, perr = resource.ResolveConfined(resRoot, fe.RelPath, o.cfg.SymlinkPolicy)
				if perr != nil {
					_ = os.RemoveAll(stageDir)
					_ = o.persistJournal(ctx, j, StateRolledBack, perr.Error())
					return nil, perr
				}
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
		res, ok := currentResMap[rm.ID]
		if !ok {
			continue
		}
		_, curFiles, serr := resource.ScanResource(res, o.cfg.SymlinkPolicy)
		if serr != nil {
			continue
		}
		for _, sf := range curFiles {
			if !expectedByTarget[normalizePathKey(sf.AbsPath)] {
				deletions = append(deletions, SwappedEntry{
					ResourceID:    rm.ID,
					TargetPath:    sf.AbsPath,
					Action:        "delete",
					ExistedBefore: true,
					Mode:          uint32(sf.Mode),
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
	if err := o.persistJournal(ctx, j, StateAtomicSwapping, ""); err != nil {
		return nil, err
	}
	backupIdx := 0
	swapErr := func() error {
		for _, p := range plans {
			if p.resKind == "postgres" {
				if err := resource.RestorePostgres(ctx, p.resDSN, p.stagedPath); err != nil {
					return err
				}
				report.FilesRestored++
				continue
			}

			// Backup SQLite sidecars (-wal, -shm) and remove them before swapping DB file.
			if p.resKind == "sqlite" {
				for _, suffix := range []string{"-wal", "-shm"} {
					sidecar := p.targetPath + suffix
					if info, serr := os.Stat(sidecar); serr == nil && !info.IsDir() {
						bPath := filepath.Join(rollbackDir, fmt.Sprintf("rb-%06d.bak", backupIdx))
						backupIdx++
						if cerr := copyFileSync(sidecar, bPath); cerr != nil {
							return cerr
						}
						entry := SwappedEntry{
							ResourceID:    p.resID,
							TargetPath:    sidecar,
							BackupPath:    bPath,
							Action:        "delete",
							ExistedBefore: true,
						}
						_ = os.Remove(sidecar)
						entry.Applied = true
						j.SwappedFiles = append(j.SwappedFiles, entry)
					}
				}
			}

			entry := SwappedEntry{
				ResourceID: p.resID,
				TargetPath: p.targetPath,
				Mode:       p.file.Mode,
			}
			if linfo, lerr := os.Lstat(p.targetPath); lerr == nil {
				entry.Action = "replace"
				entry.ExistedBefore = true
				if linfo.Mode()&os.ModeSymlink == 0 && !linfo.IsDir() {
					bPath := filepath.Join(rollbackDir, fmt.Sprintf("rb-%06d.bak", backupIdx))
					backupIdx++
					if cerr := copyFileSync(p.targetPath, bPath); cerr != nil {
						return cerr
					}
					entry.BackupPath = bPath
				}
			} else {
				entry.Action = "create"
				entry.ExistedBefore = false
			}
			// Persist intent BEFORE mutating live target.
			j.SwappedFiles = append(j.SwappedFiles, entry)
			if err := o.persistJournal(ctx, j, StateAtomicSwapping, ""); err != nil {
				return err
			}

			if p.file.IsSymlink {
				if err := os.MkdirAll(filepath.Dir(p.targetPath), 0o755); err != nil {
					return uerr.IO("mkdir for symlink "+p.targetPath, err)
				}
				_ = os.Remove(p.targetPath)
				if err := os.Symlink(filepath.FromSlash(p.file.SymlinkTarget), p.targetPath); err != nil {
					return uerr.IO("restore symlink "+p.targetPath, err)
				}
			} else {
				perm := os.FileMode(p.file.Mode)
				if perm == 0 {
					perm = 0o644
				}
				if err := atomicInstallFile(p.stagedPath, p.targetPath, opID, perm); err != nil {
					return err
				}
				if p.file.ModTimeNano > 0 {
					mt := time.Unix(0, p.file.ModTimeNano)
					_ = os.Chtimes(p.targetPath, mt, mt)
				}
			}
			j.SwappedFiles[len(j.SwappedFiles)-1].Applied = true
			if err := o.persistJournal(ctx, j, StateAtomicSwapping, ""); err != nil {
				return err
			}
			report.FilesRestored++

			// Allow fault injection midway through swap (after at least one live file changed!).
			if err := o.checkFault(StateAtomicSwapping, opID); err != nil {
				return err
			}
		}

		for _, del := range deletions {
			bPath := filepath.Join(rollbackDir, fmt.Sprintf("rb-%06d.bak", backupIdx))
			backupIdx++
			if err := copyFileSync(del.TargetPath, bPath); err != nil {
				return err
			}
			del.BackupPath = bPath
			j.SwappedFiles = append(j.SwappedFiles, del)
			if err := o.persistJournal(ctx, j, StateAtomicSwapping, ""); err != nil {
				return err
			}
			_ = os.Chmod(del.TargetPath, 0o600)
			if err := os.Remove(del.TargetPath); err != nil && !os.IsNotExist(err) {
				return uerr.IO("remove extra file "+del.TargetPath, err)
			}
			j.SwappedFiles[len(j.SwappedFiles)-1].Applied = true
			if err := o.persistJournal(ctx, j, StateAtomicSwapping, ""); err != nil {
				return err
			}
			report.FilesDeleted++
		}
		return nil
	}()

	if swapErr != nil {
		// If a fault was explicitly injected simulating SIGKILL, return immediately leaving torn journal!
		if o.faultInjector != nil && strings.Contains(swapErr.Error(), "injected fault") {
			return nil, swapErr
		}
		_ = o.rollbackJournal(ctx, j)
		_ = os.RemoveAll(stageDir)
		report.State = StateRolledBack
		report.RolledBack = true
		return report, swapErr
	}

	// State 9: PROBING_HEALTH
	if err := o.persistJournal(ctx, j, StateProbingHealth, ""); err != nil {
		return nil, err
	}
	if len(opts.HealthProbes) > 0 {
		hResults, allOK := o.health.RunAll(ctx, opts.HealthProbes)
		j.HealthResults = hResults
		report.HealthResults = hResults
		if !allOK {
			// Automatic rollback on post-recovery health probe failure!
			if rbErr := o.rollbackJournal(ctx, j); rbErr != nil {
				_ = o.persistJournal(ctx, j, StateQuarantined, "health failed AND rollback failed: "+rbErr.Error())
				return report, uerr.HealthCheckFailed("post-recovery health failed and rollback failed: " + rbErr.Error())
			}
			_ = os.RemoveAll(stageDir)
			report.State = StateRolledBack
			report.RolledBack = true
			report.DurationMS = time.Since(start).Milliseconds()
			if o.audit != nil {
				_, _ = o.audit.Log(ctx, opts.CorrelationID, "recovery.health_rollback", opts.Actor, map[string]any{
					"op_id":                opID,
					"target_checkpoint_id": opts.CheckpointID,
					"safety_checkpoint_id": j.PreRecoveryCheckpointID,
					"health_results":       hResults,
				})
			}
			return report, uerr.HealthCheckFailed("post-recovery health probe failed; automatically rolled back to pre-recovery state")
		}
	}
	if err := o.checkFault(StateProbingHealth, opID); err != nil {
		return nil, err
	}

	// State 10: COMMITTED
	_ = os.RemoveAll(stageDir)
	if err := o.persistJournal(ctx, j, StateCommitted, ""); err != nil {
		return nil, err
	}
	report.State = StateCommitted
	report.DurationMS = time.Since(start).Milliseconds()
	if o.audit != nil {
		_, _ = o.audit.Log(ctx, opts.CorrelationID, "recovery.commit", opts.Actor, map[string]any{
			"op_id":                opID,
			"target_checkpoint_id": opts.CheckpointID,
			"safety_checkpoint_id": j.PreRecoveryCheckpointID,
			"files_restored":       report.FilesRestored,
			"files_deleted":        report.FilesDeleted,
			"duration_ms":          report.DurationMS,
		})
	}
	return report, nil
}

// rollbackJournal reverts all swapped files in reverse order using backup copies.
func (o *Orchestrator) rollbackJournal(ctx context.Context, j *Journal) error {
	if err := o.persistJournal(ctx, j, StateRollingBack, j.Error); err != nil {
		return err
	}
	var firstErr error
	for i := len(j.SwappedFiles) - 1; i >= 0; i-- {
		sf := j.SwappedFiles[i]
		if !sf.Applied && !sf.ExistedBefore {
			continue
		}
		if sf.ExistedBefore && sf.BackupPath != "" {
			if _, serr := os.Stat(sf.BackupPath); serr == nil {
				perm := os.FileMode(sf.Mode)
				if perm == 0 {
					perm = 0o644
				}
				if err := atomicInstallFile(sf.BackupPath, sf.TargetPath, j.OpID+"-rb", perm); err != nil && firstErr == nil {
					firstErr = err
				}
				continue
			}
		}
		if !sf.ExistedBefore {
			_ = os.Chmod(sf.TargetPath, 0o600)
			if err := os.Remove(sf.TargetPath); err != nil && !os.IsNotExist(err) && firstErr == nil {
				firstErr = err
			}
		}
	}
	if firstErr != nil {
		_ = o.persistJournal(ctx, j, StateQuarantined, "rollback incomplete: "+firstErr.Error())
		return firstErr
	}
	return o.persistJournal(ctx, j, StateRolledBack, "rolled back cleanly")
}

// Doctor inspects WAIJ journals and staging directories for interrupted operations.
// When heal=true, reconciles torn swaps via rollback and cleans abandoned staging workspaces.
func (o *Orchestrator) Doctor(ctx context.Context, heal bool, corrID, actor string) (*DoctorReport, error) {
	report := &DoctorReport{
		Healthy:  true,
		Healed:   heal,
		Findings: []DoctorFinding{},
	}

	seenOps := make(map[string]bool)
	entries, err := os.ReadDir(o.layout.JournalDir())
	if err != nil && !os.IsNotExist(err) {
		return nil, uerr.IO("read journal dir", err)
	}
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".json") {
			continue
		}
		jPath := filepath.Join(o.layout.JournalDir(), de.Name())
		raw, rerr := os.ReadFile(jPath)
		if rerr != nil {
			continue
		}
		var j Journal
		if uerr := json.Unmarshal(raw, &j); uerr != nil {
			report.Healthy = false
			report.Findings = append(report.Findings, DoctorFinding{
				OpID:    strings.TrimSuffix(de.Name(), ".json"),
				Kind:    "corrupt_journal",
				Details: "invalid journal JSON: " + uerr.Error(),
			})
			continue
		}
		seenOps[j.OpID] = true
		if j.State.IsTerminal() {
			continue
		}
		report.Healthy = false
		finding := DoctorFinding{
			OpID:    j.OpID,
			State:   j.State,
			Kind:    "torn_journal",
			Details: fmt.Sprintf("interrupted operation in state %s (target=%s, safety=%s)", j.State, j.TargetCheckpointID, j.PreRecoveryCheckpointID),
		}
		if heal {
			stageDir := o.layout.OpStagingDir(j.OpID)
			switch j.State {
			case StateAtomicSwapping, StateProbingHealth, StateRollingBack:
				if rbErr := o.rollbackJournal(ctx, &j); rbErr != nil {
					finding.ActionTaken = "rollback_failed: " + rbErr.Error()
				} else {
					finding.ActionTaken = "rolled_back_to_pre_recovery_state"
				}
				_ = os.RemoveAll(stageDir)
			default:
				// Interrupted strictly before live mutations began: safe to discard staging & mark rolled back.
				_ = os.RemoveAll(stageDir)
				_ = o.persistJournal(ctx, &j, StateRolledBack, "healed by doctor: aborted pre-swap")
				finding.ActionTaken = "cleaned_staging_marked_rolled_back"
			}
			if o.audit != nil {
				_, _ = o.audit.Log(ctx, corrID, "doctor.heal", actor, map[string]any{
					"op_id":        j.OpID,
					"prior_state":  finding.State,
					"action_taken": finding.ActionTaken,
				})
			}
		}
		report.Findings = append(report.Findings, finding)
	}

	// Check for orphaned staging directories without matching active journals.
	stEntries, serr := os.ReadDir(o.layout.StagingDir())
	if serr == nil {
		for _, de := range stEntries {
			if !de.IsDir() {
				continue
			}
			opID := de.Name()
			if seenOps[opID] {
				continue
			}
			report.Healthy = false
			f := DoctorFinding{
				OpID:    opID,
				Kind:    "orphan_staging",
				Details: "orphaned staging directory without journal",
			}
			if heal {
				_ = os.RemoveAll(filepath.Join(o.layout.StagingDir(), opID))
				f.ActionTaken = "removed_orphan_staging"
			}
			report.Findings = append(report.Findings, f)
		}
	}
	if heal && len(report.Findings) > 0 {
		allHealed := true
		for _, f := range report.Findings {
			if strings.HasPrefix(f.ActionTaken, "rollback_failed") || f.Kind == "corrupt_journal" {
				allHealed = false
			}
		}
		report.Healthy = allHealed
	}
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
		hRes, ok := o.health.RunAll(ctx, opts.HealthProbes)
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
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return uerr.IO("fsync staged file "+dstPath, err)
	}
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

func atomicInstallFile(srcPath, dstPath, suffix string, perm os.FileMode) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return uerr.IO("mkdir "+dir, err)
	}
	tmpPath := filepath.Join(dir, fmt.Sprintf(".%s.ure-tmp-%s", filepath.Base(dstPath), suffix))
	if err := copyFileSync(srcPath, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = os.Chmod(tmpPath, perm)
	_ = os.Chmod(dstPath, 0o600)
	if err := os.Rename(tmpPath, dstPath); err != nil {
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
	return strings.ToLower(clean)
}
