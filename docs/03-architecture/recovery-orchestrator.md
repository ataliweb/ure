# Recovery Orchestrator (12-State WAIJ Engine)

The Recovery Orchestrator eliminates the **torn-recovery / double-fault paradox**: if a restoration crashes mid-way or leaves the application unable to boot, the workspace must remain deterministically recoverable to a verified baseline.

## The 12-State Write-Ahead Intent Journal (WAIJ)

Every recovery execution generates a unique `<op_id>` and persists state transitions durably to `<storage>/journal/<op_id>.json` **before** performing the side effect of that state:

```mermaid
stateDiagram-v2
    [*] --> INIT
    INIT --> VALIDATING_POLICY
    VALIDATING_POLICY --> VERIFYING_MANIFEST
    VALIDATING_POLICY --> ABORTED: Policy / Approval / WORM Error (Exit 5)
    VERIFYING_MANIFEST --> SAFETY_CHECKPOINT
    VERIFYING_MANIFEST --> ABORTED: Integrity / Signature Error (Exit 4)
    SAFETY_CHECKPOINT --> STAGING_CHUNKS
    STAGING_CHUNKS --> VERIFYING_STAGED
    VERIFYING_STAGED --> ATOMIC_SWAPPING
    VERIFYING_STAGED --> ABORTED: Corrupt or Missing Chunk (Exit 4)
    ATOMIC_SWAPPING --> PROBING_HEALTH
    PROBING_HEALTH --> COMMITTED: All Probes Pass (Exit 0)
    PROBING_HEALTH --> ROLLING_BACK: Probe Fails
    ROLLING_BACK --> ROLLED_BACK: Reverted to Safety Checkpoint (Exit 6)
    ROLLING_BACK --> QUARANTINED: Rollback Failed (Manual Action / doctor --heal)
    COMMITTED --> [*]
    ROLLED_BACK --> [*]
    ABORTED --> [*]
    QUARANTINED --> [*]
```

| # | State | Durable Action & Guarantee |
| --- | --- | --- |
| 1 | `INIT` | Record target `checkpoint_id`, operator metadata, health probe specs, and timestamp |
| 2 | `VALIDATING_POLICY` | Check `require_approval` (`--approve`), rate limit (`max_recoveries_per_hour`), `immutable_globs`, and `require_signed` |
| 3 | `VERIFYING_MANIFEST` | Parse canonical manifest, verify Merkle root and optional detached Ed25519 signature |
| 4 | `SAFETY_CHECKPOINT` | Capture & pin immutable `pre_recovery_checkpoint_id` (skipped only if `--skip-safety` is passed) |
| 5 | `STAGING_CHUNKS` | Stream, AEAD-decrypt, Zstd-decompress, and assemble target files into `<storage>/staging/<op_id>/` |
| 6 | `VERIFYING_STAGED` | Re-hash every staged file and validate canonical path confinement + symlink policies |
| 7 | `ATOMIC_SWAPPING` | Swap verified staged files into target locations (same-FS atomic rename; cross-device journaled copy) |
| 8 | `PROBING_HEALTH` | Execute configured HTTP, TCP, and SQLite post-recovery probes |
| 9 | `COMMITTED` | Clean staging workspace, record completion in `history` and audit ledger; exit `0` |
| 10 | `ROLLING_BACK` | Triggered automatically when health probes fail; stage and swap back `pre_recovery_checkpoint_id` |
| 11 | `ROLLED_BACK` | Safety baseline restored cleanly; record event in audit ledger; exit `6` (`ERR_HEALTH_CHECK_FAILED`) |
| 12 | `QUARANTINED` | Double-fault safeguard (e.g., rollback encountered disk-full or locked handle); preserves journal & safety checkpoint for `ure doctor --heal` |

*(Validation failures before swap cleanly terminate in `ABORTED` without touching live targets.)*

## Why Pinning `pre_recovery_checkpoint_id` Matters

If a retry occurred without pinning `pre_recovery_checkpoint_id`, the retry could mistakenly snapshot the half-restored broken files as its "safety baseline." By persisting the exact `pre_recovery_checkpoint_id` inside `journal/<op_id>.json` before `ATOMIC_SWAPPING`, both automatic rollback and `ure doctor --heal` always reference the original uncorrupted pre-recovery state.

## Crash Reconciliation (`ure doctor --heal`)

| Interrupted Journal State | Reconciliation Action |
| --- | --- |
| `INIT`, `VALIDATING_POLICY`, `VERIFYING_MANIFEST`, `SAFETY_CHECKPOINT` | No live target mutated; mark `ABORTED`, remove partial staging artifacts |
| `STAGING_CHUNKS`, `VERIFYING_STAGED` | Live targets still untouched; remove `<storage>/staging/<op_id>/`, mark `ABORTED` |
| `ATOMIC_SWAPPING` | Restore live targets from pinned `pre_recovery_checkpoint_id`, verify, clean staging, mark `ROLLED_BACK` |
| `PROBING_HEALTH` | Re-run probes or roll back to `pre_recovery_checkpoint_id` depending on heal policy |
| `ROLLING_BACK`, `QUARANTINED` | Re-verify safety checkpoint chunks and attempt clean revert; report explicit errors if OS locks or disk exhaustion remain |

## Post-Recovery Health Evaluators

Configured via CLI flags (`ure recovery execute` / `rehearsal`), HTTP API body, or SDK calls:

- **`http` (`--health-http <url>`)**: Performs HTTP `GET` and asserts `2xx` status within configured timeout.
- **`tcp` (`--health-tcp <host:port>`)**: Confirms TCP listener accepts connections.
- **`sqlite` (`--health-sqlite <path>`)**: Opens database read-only and executes `PRAGMA integrity_check`.

Untrusted checkpoint manifests **can never** supply executable commands or probe scripts.

## Saga & Compensating Transaction Coordination

For operations mixing local resources with external side effects, the orchestrator pairs a baseline checkpoint with ordered compensations stored in `metadata.db` (`ure tx begin` -> `ure tx compensate` -> `ure tx commit` / `tx abort`). See [Compensating Transactions](../07-recovery/compensating-transactions.md) and [Recovery State Machine Specification](../13-design/recovery-state-machine.md).
