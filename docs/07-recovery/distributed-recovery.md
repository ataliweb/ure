# Distributed Recovery & Honest Boundaries

Distributed workflows routinely span heterogeneous systems that do **not** share a single lock manager or ACID commit protocol: local files, SQLite databases, PostgreSQL clusters, object stores, message queues, DNS records, and external SaaS APIs.

URE enforces **honest distributed systems semantics** instead of promising illusory global rollback.

## Consistency Guarantee Spectrum

| Resource Boundary | Mechanism | Real Guarantee |
| --- | --- | --- |
| **Same-FS Local Files & Dirs** | WAIJ two-phase staging + atomic rename | Crash-recoverable atomic per-file swap |
| **Cross-Device Local Mounts** | WAIJ journaled copy + verify + replace | Crash-recoverable via `ure doctor --heal`; brief swap window |
| **SQLite Database** | Consistent online snapshot + `PRAGMA integrity_check` | Point-in-time snapshot restore (writers must be quiesced) |
| **PostgreSQL Database** | Logical dump/restore via `--dsn` | Point-in-time logical snapshot (not continuous WAL PITR) |
| **External HTTP / Webhook / SaaS API** | Ordered **Saga Compensations** | Best-effort reverse-order semantic undo (must be idempotent!) |
| **Irreversible External Events** (e.g., sent email, settled wire transfer) | None — cannot "unsend" | Record reconciliation / manual ticket compensation |

## Architectural Model: Local Baseline + Saga Log

```mermaid
sequenceDiagram
    participant App as Orchestrating App
    participant URE as URE Core / Saga Engine
    participant Disk as Local Resources
    participant Ext as External HTTP / SQL Services

    App->>URE: tx begin --label "release-2.0"
    URE->>Disk: Seal immutable baseline checkpoint
    App->>Ext: Step 1: Register webhook / reserve quota
    App->>URE: tx compensate --kind http --target ".../undo-1"
    App->>Disk: Step 2: Mutate local config & SQLite
    App->>Ext: Step 3: Health check fails / upstream timeout!
    App->>URE: tx abort <tx_id> --approve
    URE->>Disk: Two-phase WAIJ restore to baseline checkpoint
    URE->>Ext: Execute compensations in reverse order (LIFO)
    URE-->>App: Audit record & final tx status
```

## Multi-Node Operational Guidance (`v0.1.0`)

Because `v0.1.0` uses SQLite WAL (`metadata.db`) per workspace, do **not** mount the same `.ure/metadata.db` over NFS/SMB for simultaneous multi-node writes. Instead:
- Run one URE workspace per node/host (or container volume) with local `workspace.lock`.
- Coordinate cross-node releases through your CI/CD orchestrator using explicit `idempotency_key`s and HTTP REST v1 (`ure serve`).
- Replicate immutable CAS objects off-host to S3-compatible storage (see [`docs/06-integrations/s3-compatible-storage.md`](../06-integrations/s3-compatible-storage.md)).

## Related Documents

- [Compensating Transactions](compensating-transactions.md)
- [ADR-008 Distributed Recovery & Boundaries](../13-design/architecture-decisions/ADR-008-distributed-recovery-and-boundaries.md)
- [ADR-009 Sagas & Compensating Transactions](../13-design/architecture-decisions/ADR-009-sagas-and-compensating-transactions.md)
