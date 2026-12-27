# Recovery State Machine Specification (WAIJ)

This specification formalizes the **12-State Write-Ahead Intent Journal (WAIJ)** recovery protocol guaranteeing crash-only recoverability against `SIGKILL`, power loss, disk exhaustion, corrupt chunks, and failing post-recovery health checks.

## 1. Complete State Diagram

```mermaid
stateDiagram-v2
    [*] --> INIT
    INIT --> VALIDATING_POLICY
    VALIDATING_POLICY --> VERIFYING_MANIFEST
    VALIDATING_POLICY --> ABORTED: ERR_POLICY / ERR_APPROVAL_REQUIRED (Exit 5)
    VERIFYING_MANIFEST --> SAFETY_CHECKPOINT
    VERIFYING_MANIFEST --> ABORTED: ERR_INTEGRITY / ERR_SIGNATURE (Exit 4)
    SAFETY_CHECKPOINT --> STAGING_CHUNKS
    STAGING_CHUNKS --> VERIFYING_STAGED
    VERIFYING_STAGED --> ATOMIC_SWAPPING
    VERIFYING_STAGED --> ABORTED: ERR_CRYPTO / ERR_INTEGRITY / ERR_IO (Exit 4 or 1)
    ATOMIC_SWAPPING --> PROBING_HEALTH
    PROBING_HEALTH --> COMMITTED: All Probes Pass (Exit 0)
    PROBING_HEALTH --> ROLLING_BACK: Probe Failed
    ROLLING_BACK --> ROLLED_BACK: Reverted to Safety Checkpoint (Exit 6)
    ROLLING_BACK --> QUARANTINED: Secondary Fault During Rollback
    COMMITTED --> [*]
    ROLLED_BACK --> [*]
    ABORTED --> [*]
    QUARANTINED --> [*]
```

## 2. State Persistence Invariant

Every state transition MUST persist `<storage>/journal/<op_id>.json` atomically (`write temp -> fsync -> rename`) **before** executing side effects associated with the destination state.

### Journal Record Logical Fields

| Field | Description |
| --- | --- |
| `op_id` | Globally unique recovery operation identifier |
| `state` | One of the exact state names above |
| `target_checkpoint_id` | Checkpoint being restored |
| `pre_recovery_checkpoint_id` | Pinned safety baseline captured in `SAFETY_CHECKPOINT` (immutable once written!) |
| `staging_dir` | `<storage>/staging/<op_id>/` |
| `started_at` / `updated_at` | UTC RFC 3339 timestamps |
| `health_probes` | Operator-supplied probe specs (never loaded from manifest) |
| `error_code` / `error_message` | Scrubbed reason if aborted, rolled back, or quarantined |
| `transitions` | Ordered timestamped log of visited states |

## 3. Formal Transition Rules & Crash Guarantees

| State | Live Targets Modified? | If Process Killed Here -> `ure doctor --heal` Action |
| --- | --- | --- |
| `INIT` | No | Mark `ABORTED`; release stale lock |
| `VALIDATING_POLICY` | No | Mark `ABORTED` |
| `VERIFYING_MANIFEST` | No | Mark `ABORTED` |
| `SAFETY_CHECKPOINT` | No | Mark `ABORTED`; retain valid completed checkpoint (if sealed) or allow GC |
| `STAGING_CHUNKS` | No | Delete `<storage>/staging/<op_id>/`; mark `ABORTED` |
| `VERIFYING_STAGED` | No | Delete `<storage>/staging/<op_id>/`; mark `ABORTED` |
| `ATOMIC_SWAPPING` | **Possibly partial** | Restore all registered targets from pinned `pre_recovery_checkpoint_id`; clean staging; mark `ROLLED_BACK` |
| `PROBING_HEALTH` | **Yes (swapped)** | Re-run probes if idempotent or revert to pinned `pre_recovery_checkpoint_id`; mark terminal state |
| `ROLLING_BACK` | **Reverting** | Re-complete revert from pinned `pre_recovery_checkpoint_id`; mark `ROLLED_BACK` (or `QUARANTINED` on persistent OS fault) |
| `COMMITTED` | Yes (finalized) | Terminal success; ensure staging deleted |
| `ROLLED_BACK` | Reverted to baseline | Terminal safe rollback; ensure staging deleted |
| `ABORTED` | No | Terminal pre-swap abort; ensure staging deleted |
| `QUARANTINED` | Uncertain / blocked | **Preserve everything** (`journal`, `staging`, `pre_recovery_checkpoint_id`) until operator resolves disk/lock fault and re-runs `ure doctor --heal` |

## 4. Safety Invariant Against GC Race

During mark-and-sweep garbage collection (`ure gc`), the **Mark phase** treats every `pre_recovery_checkpoint_id` and `target_checkpoint_id` referenced by any **non-terminal** journal (`state` not in `{COMMITTED, ROLLED_BACK, ABORTED}`) as a **root**. Even an unpinned safety baseline cannot be swept while a recovery is in flight or `QUARANTINED`.

## 5. Double-Fault Safety Proof Sketch

1. Live state is untouched throughout states 1–6.
2. Entering state 7 (`ATOMIC_SWAPPING`) requires both (a) a durably recorded `pre_recovery_checkpoint_id` (unless operator explicitly passed `--skip-safety`) and (b) 100% hash-verified staged files in `<storage>/staging/<op_id>/`.
3. Any crash or probe failure during states 7–8 always resolves against the **immutable** `pre_recovery_checkpoint_id`, never re-snapshotting torn live files as a replacement baseline.
