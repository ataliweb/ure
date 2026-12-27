# Recovery State Machine Specification (WAIJ)

This specification formalizes the **12-State Write-Ahead Intent Journal (WAIJ)** recovery protocol guaranteeing crash-only recoverability against `SIGKILL`, power loss, disk exhaustion, corrupt chunks, and failing post-recovery health checks.

## 1. Complete State Diagram

```mermaid
stateDiagram-v2
    [*] --> INIT
    INIT --> VALIDATING_POLICY
    VALIDATING_POLICY --> VERIFYING_SOURCE
    VALIDATING_POLICY --> ROLLED_BACK: Policy / Approval Error (Exit 5)
    VERIFYING_SOURCE --> SAFETY_CHECKPOINTED
    VERIFYING_SOURCE --> ROLLED_BACK: Integrity / Signature Error (Exit 4)
    SAFETY_CHECKPOINTED --> STAGING_ARTIFACTS
    STAGING_ARTIFACTS --> VERIFYING_STAGED
    VERIFYING_STAGED --> PRE_COMMIT_BARRIER
    STAGING_ARTIFACTS --> ROLLED_BACK: Corrupt or Missing Chunk (Exit 4)
    VERIFYING_STAGED --> ROLLED_BACK: Staged File Differs (Exit 4)
    PRE_COMMIT_BARRIER --> ATOMIC_SWAPPING
    ATOMIC_SWAPPING --> PROBING_HEALTH
    ATOMIC_SWAPPING --> ROLLING_BACK: Swap Error
    PROBING_HEALTH --> COMMITTED: All Probes Pass (Exit 0)
    PROBING_HEALTH --> ROLLING_BACK: Probe Fails
    ROLLING_BACK --> ROLLED_BACK: Live State Put Back (Exit 6)
    ROLLING_BACK --> QUARANTINED: Rollback Failed
    QUARANTINED --> ROLLED_BACK: ure doctor --heal
    COMMITTED --> [*]
    ROLLED_BACK --> [*]
```

## 2. State Persistence Invariant

Every state transition MUST persist `<storage>/journal/<op_id>.json` atomically (`write temp -> fsync -> rename`) **before** executing side effects associated with the destination state.

### Journal Record Logical Fields

| Field | Description |
| --- | --- |
| `op_id` | Globally unique recovery operation identifier |
| `state` | One of the exact state names above |
| `target_checkpoint_id` | Checkpoint being restored |
| `kind` | Operation kind, for example `recovery` |
| `pre_recovery_checkpoint_id` | Pinned safety baseline captured in `SAFETY_CHECKPOINTED` (immutable once written!) |
| `swapped_files` | One entry per live change: path, backup location, digest, mode, modification time, link target, created directories |
| `health_results` | Outcome of every probe |
| `history` | Ordered `{state, timestamp}` log of visited states |
| `error` | Scrubbed reason if rolled back or quarantined |
| `superseded_by` | Later committed recovery that made rolling this one back unsafe |
| `started_at` / `updated_at` / `completed_at` | UTC RFC 3339 timestamps |

## 3. Formal Transition Rules & Crash Guarantees

| State | Live Targets Modified? | If Process Killed Here -> `ure doctor --heal` Action |
| --- | --- | --- |
| `INIT`, `VALIDATING_POLICY`, `VERIFYING_SOURCE` | No | Mark `ROLLED_BACK` |
| `SAFETY_CHECKPOINTED` | No | Mark `ROLLED_BACK`; the safety checkpoint stays |
| `STAGING_ARTIFACTS`, `VERIFYING_STAGED`, `PRE_COMMIT_BARRIER` | No | Delete `<storage>/staging/<op_id>/`; mark `ROLLED_BACK` |
| `ATOMIC_SWAPPING` | **Possibly partial** | Put back every file named in `swapped_files`; mark `ROLLED_BACK` |
| `PROBING_HEALTH` | **Yes (swapped)** | Same: put the files back. Probes are not run again |
| `ROLLING_BACK` | **Reverting** | Finish putting the files back; mark `ROLLED_BACK`, or `QUARANTINED` if a fault persists |
| `COMMITTED` | Yes (finalized) | Terminal success; leftover staging is removed |
| `ROLLED_BACK` | Reverted, or never changed | Terminal; leftover staging is removed |
| `QUARANTINED` | Uncertain / blocked | Keep journal, backups and safety checkpoint; retry the rollback on every `--heal` until the disk or lock fault is gone |

The rollback refuses to start if any needed backup is missing: a half-done rollback would be worse than an unresolved one. If a later recovery of the same paths was committed, the older journal is marked `superseded_by` instead of being rolled back.

## 4. Safety Invariant Against GC Race

During mark-and-sweep garbage collection (`ure gc`), the **Mark phase** treats every `pre_recovery_checkpoint_id` and `target_checkpoint_id` referenced by any **non-terminal** journal (`state` not in `{COMMITTED, ROLLED_BACK}`) as a **root**. Even an unpinned safety baseline cannot be swept while a recovery is in flight or `QUARANTINED`.

## 5. Double-Fault Safety Proof Sketch

1. Live state is untouched up to and including `PRE_COMMIT_BARRIER`.
2. Entering `ATOMIC_SWAPPING` requires both (a) a durably recorded `pre_recovery_checkpoint_id` (unless operator explicitly passed `--skip-safety`) and (b) 100% hash-verified staged files in `<storage>/staging/<op_id>/`.
3. Any crash or probe failure during states 7–8 always resolves against the **immutable** `pre_recovery_checkpoint_id`, never re-snapshotting torn live files as a replacement baseline.
