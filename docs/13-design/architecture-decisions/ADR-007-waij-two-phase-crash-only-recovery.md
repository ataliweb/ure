# ADR-007: WAIJ Two-Phase Crash-Only Recovery

- **Status**: Accepted
- **Date**: 2026-12-27
- **Deciders**: URE Architecture Maintainers

## Context

Early v1.0 recovery designs executed restoration directly over live target paths after creating a pre-recovery safety checkpoint. That introduced the **double-fault / torn-recovery paradox**: if the process suffered `SIGKILL`, power loss, or disk exhaustion midway through restoring, target files were left half-old/half-new, and a naive retry risked snapshotting that torn state as the *new* safety baseline!

## Decision

Adopt a formal **12-State Write-Ahead Intent Journal (WAIJ) & Two-Phase Staged Recovery State Machine** (detailed in [`../recovery-state-machine.md`](../recovery-state-machine.md)):

1. **Journal Before Side Effects**: Persist `<storage>/journal/<op_id>.json` atomically (`temp -> fsync -> rename`) prior to each state transition.
2. **Pin Immutable Safety Baseline**: Capture `pre_recovery_checkpoint_id` in `SAFETY_CHECKPOINTED` and pin it immutably inside the journal (unless operator explicitly passes `--skip-safety`).
3. **Stage & Verify Off-Target**: Extract, AEAD-decrypt, Zstd-decompress, hash-verify, and path-confine every target file inside `<storage>/staging/<op_id>/` **before touching live paths**.
4. **Atomic Swap**: Replace live files from verified staging (copy next to the target, then atomic rename; the same path on every mount).
5. **Post-Recovery Health Probes & Auto-Rollback**: Execute operator-supplied HTTP, TCP, and SQLite probes; on failure, automatically revert to the pinned `pre_recovery_checkpoint_id` and exit `6` (`ERR_HEALTH_CHECK_FAILED`).
6. **Quarantine & `ure doctor --heal`**: Double-faults during rollback transition to `QUARANTINED`, preserving all artifacts and GC roots until resolved safely.

## Alternatives Considered

- **Direct in-place overwrite over targets**: Rejected due to torn state on crash, corrupt chunk discovery mid-restore, and broken retry semantics.
- **Unconditional copy without health probes**: Rejected—syntactically restored files can still fail application boot or SQLite integrity checks.

## Consequences

### Positive
- Eliminates torn recovery across crashes prior to swap (`STAGING_ARTIFACTS` / `VERIFYING_STAGED` leave live state 100% untouched).
- Retries and `ure doctor --heal` always reference the original uncorrupted `pre_recovery_checkpoint_id`.
- GC mark phase protects active journal baseline references from premature chunk reclamation.

### Negative
- Requires temporary disk headroom on `<storage>` equal to the staged recovery set (`~1.2x` recommended safety margin).
- Adds one safety checkpoint capture + staged verification pass before target swap.
