# Transaction Recovery

When an application performs a multi-step local mutation—writing config files, rotating certificates, updating a SQLite database, and regenerating metadata—a **Recovery Transaction** wraps the entire unit of work in an explicit **Commit / Abort** contract anchored to an immutable baseline checkpoint.

## Checkpoints vs. Transactions

Never conflate the two concepts:

- **Checkpoint**: An immutable, point-in-time sealed snapshot stored in `manifests/` and `metadata.db`.
- **Transaction**: A mutable lifecycle scope (`OPEN` -> `COMMITTED` | `ABORTED`) created by `tx begin` that automatically binds a baseline `checkpoint_id`, records an optional `--idempotency-key`, and accumulates ordered compensations.

## CLI Workflow

```bash
# 1. Start a transaction (automatically creates baseline checkpoint)
ure tx begin --label "rotate-app-config" --idempotency-key "cfg-rot-2026-12"

# 2. Inspect active/historical transactions
ure tx list

# 3. Apply mutations across registered resources...

# 4a. On success: close cleanly
ure tx commit <tx_id>

# 4b. On failure: roll back to baseline checkpoint + execute registered compensations
ure tx abort <tx_id> --approve
```

## Idempotency Keys

Supplying `--idempotency-key <key>` prevents duplicate concurrent transactions for the same logical workflow step (e.g., retried CI jobs or webhook deliveries).

## SDK Scoped Context Managers

Using Python's `async with engine.transaction(...)` (or `try / catch` with `tx.commit()` / `tx.abort()` in TypeScript, PHP, and Go) ensures unhandled exceptions never leave broken partial state behind:

```python
async with engine.transaction(label="config-v2", idempotency_key="cfg-v2") as tx:
    await apply_config_changes()
    # Any exception raised inside this block triggers tx.abort() automatically.
```

## Crash Safety Inside Open Transactions

If the application crashes with `SIGKILL` while a transaction is `OPEN` (neither committed nor aborted), its baseline checkpoint remains durably persisted and listed under `ure tx list`. An operator or startup recovery hook can deterministically run `ure tx abort <tx_id> --approve` to return cleanly to the pre-transaction state.

## See Also

- [Distributed Recovery](distributed-recovery.md)
- [Compensating Transactions](compensating-transactions.md)
- [Python SDK](../04-sdk/python.md)
