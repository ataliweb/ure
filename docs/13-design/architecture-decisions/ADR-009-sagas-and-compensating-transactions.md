# ADR-009: Sagas and Compensating Transactions

- **Status**: Accepted
- **Date**: 2026-12-27
- **Deciders**: URE Architecture Maintainers

## Context

Application upgrades, deployment cutovers, and tenant-provisioning pipelines frequently combine **local state mutations** (configs, files, SQLite DB) with **external side effects** (registering webhooks via HTTP, updating remote SQL records, creating marker/lock files). When step 3 fails, restoring the local checkpoint from step 0 leaves external systems out of sync.

## Decision

Implement explicit **Scoped Recovery Transactions / Sagas** strictly separated from immutable checkpoints:

1. **Lifecycle Separation**:
   - `tx begin --label <label> [--idempotency-key <key>]` opens a mutable transaction anchored to an immutable baseline `checkpoint_id`.
   - `tx compensate <tx-id> --name <step> --kind <http|file_delete|sql> --target <url_or_path> [--method POST] [--payload <json>]` appends an ordered compensation step.
   - `tx commit <tx-id>` seals the transaction cleanly without rollback.
   - `tx abort <tx-id> [--approve]` executes registered compensations in **reverse (LIFO) order** and then restores registered local resources via the WAIJ orchestrator back to the baseline checkpoint.
2. **Idempotency Keys**: Optional `--idempotency-key` prevents duplicate logical transaction registration on retries.
3. **Explicit Audit & Failure Reporting**: Every compensation outcome is persisted in `metadata.db` and the audit ledger; failed remote compensations are surfaced loudly rather than masked as silent rollback success.
4. **SDK Idioms**: Mapped onto Python `async with engine.transaction(...)`, TypeScript/PHP `try/catch` scopes, and HTTP REST v1 (`/v1/transactions/*`).

## Alternatives Considered

- **Overloading `checkpoint()` / `commit(checkpoint)`**: Rejected—conflates immutable snapshots with mutable transaction state (explicitly fixed from early v1.0 drafts).
- **Arbitrary embedded shell command compensations**: Rejected on security grounds—limiting v1 compensation kinds to declarative `http`, `file_delete`, and `sql` constrains attack surface.

## Consequences

### Positive
- Clean conceptual separation between immutable point-in-time checkpoints and mutable transactional scopes.
- Unified Saga ergonomics across CLI, HTTP REST v1, Python, TypeScript/Node.js, PHP, and Go.

### Negative
- Correctness of external undo depends on the application author supplying **idempotent** compensation handlers.
- Irreversible external actions (sent email, bank settlement) still require business-level forward remediation rather than automated abort.
