# Recovery Orchestrator (12-State WAIJ Engine)

The Recovery Orchestrator eliminates the **torn-recovery / double-fault paradox**: if a restoration crashes mid-way or leaves the application unable to boot, the workspace must remain deterministically recoverable to a verified baseline.

## The 12-State Write-Ahead Intent Journal (WAIJ)

Every recovery execution generates a unique `<op_id>` and persists state transitions durably to `<storage>/journal/<op_id>.json` **before** performing the side effect of that state:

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
    VERIFYING_STAGED --> ROLLED_BACK: Corrupt or Missing Chunk (Exit 4)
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

| # | State | Durable Action & Guarantee |
| --- | --- | --- |
| 1 | `INIT` | Record target `checkpoint_id`, operator metadata, health probe specs, and timestamp |
| 2 | `VALIDATING_POLICY` | Check `require_approval` (`--approve`), rate limit (`max_recoveries_per_hour`), `immutable_globs` (matching changes need `--approve`), and `require_signed` |
| 3 | `VERIFYING_SOURCE` | Parse canonical manifest, verify Merkle root and optional detached Ed25519 signature. The registration decides the target: a resource that is no longer registered, or has another kind, is refused (`ERR_INVALID_INPUT`) |
| 4 | `SAFETY_CHECKPOINTED` | Capture & pin immutable `pre_recovery_checkpoint_id` (skipped only if `--skip-safety` is passed) |
| 5 | `STAGING_ARTIFACTS` | Stream, AEAD-decrypt, Zstd-decompress, and assemble target files into `<storage>/staging/<op_id>/` |
| 6 | `VERIFYING_STAGED` | Re-hash every staged file and validate canonical path confinement + symlink policies |
| 7 | `PRE_COMMIT_BARRIER` | Last point without live changes; a cancelled request stops here cleanly |
| 8 | `ATOMIC_SWAPPING` | Audit `recovery.start`, back up and journal the live files, then replace or delete them. Each file is copied next to its target and renamed there, so `<storage>` may be on another mount |
| 9 | `PROBING_HEALTH` | Execute configured HTTP, TCP, and SQLite post-recovery probes |
| 10 | `COMMITTED` | Clean staging workspace, record completion in `history` and audit ledger; exit `0` |
| 11 | `ROLLING_BACK` | Swap or probe failed: put the backed-up files back in reverse order, including mode, modification time, symlinks and directories |
| 12 | `ROLLED_BACK` | Safety baseline restored cleanly; record event in audit ledger; exit `6` (`ERR_HEALTH_CHECK_FAILED`) |
| — | `QUARANTINED` | Not a normal step: the rollback itself failed (disk full, locked handle). Journal, backups and safety checkpoint are kept for `ure doctor --heal` |

*(Failures before the swap also end in `ROLLED_BACK`; live targets were never touched.)*

## Why Pinning `pre_recovery_checkpoint_id` Matters

If a retry occurred without pinning `pre_recovery_checkpoint_id`, the retry could mistakenly snapshot the half-restored broken files as its "safety baseline." By persisting the exact `pre_recovery_checkpoint_id` inside `journal/<op_id>.json` before `ATOMIC_SWAPPING`, both automatic rollback and `ure doctor --heal` always reference the original uncorrupted pre-recovery state.

## Crash Reconciliation (`ure doctor --heal`)

| Interrupted Journal State | Reconciliation Action |
| --- | --- |
| Any state up to `PRE_COMMIT_BARRIER` | No live target was changed: remove staging, mark `ROLLED_BACK` |
| `ATOMIC_SWAPPING`, `PROBING_HEALTH`, `ROLLING_BACK` | Put the backed-up files back, verify, mark `ROLLED_BACK`. Probes are not run again |
| `QUARANTINED` | Retry the rollback; if a backup is missing, nothing is changed and the operation stays unresolved |
| `QUARANTINED`, but a later recovery of the same paths was committed | Rolling back would overwrite newer data: mark it superseded and keep the backups |
| Unreadable journal | Report `corrupt_journal` and keep its staging directory; an operator must look at it |
| `COMMITTED` / `ROLLED_BACK` with leftover staging | Remove the leftovers |

`ure doctor` exits `0` only when nothing is left unresolved; `ure doctor --heal` exits `1` if it could not resolve everything.

## Post-Recovery Health Evaluators

Configured via CLI flags (`ure recovery execute` / `rehearsal`), HTTP API body, or SDK calls:

- **`http` (`--health-http <url>`)**: Performs HTTP `GET` and asserts a `2xx` status (or exactly `expected_status`, HTTP API and SDKs) within the timeout.
- **`tcp` (`--health-tcp <host:port>`)**: Confirms TCP listener accepts connections.
- **`sqlite` (`--health-sqlite <path>`)**: Opens database read-only and executes `PRAGMA integrity_check`.

## Rules for Live Files

- Symlinks and Windows junctions on the way to a target are refused under `symlink_policy: deny`; sockets, pipes and devices are never replaced.
- Nothing inside `<storage>` is captured or restored, even if a registered directory contains it.
- Mode, modification time and, on Unix, owner and group are kept (the owner as far as the process may set it).
- On rollback, the paths in the journal are checked again, so a manipulated journal cannot write elsewhere.

Untrusted checkpoint manifests **can never** supply executable commands or probe scripts.

## Saga & Compensating Transaction Coordination

For operations mixing local resources with external side effects, the orchestrator pairs a baseline checkpoint with ordered compensations stored in `metadata.db` (`ure tx begin` -> `ure tx compensate` -> `ure tx commit` / `tx abort`). See [Compensating Transactions](../07-recovery/compensating-transactions.md) and [Recovery State Machine Specification](../13-design/recovery-state-machine.md).
