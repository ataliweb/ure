# ADR-008: Distributed Recovery and Honest Consistency Boundaries

- **Status**: Accepted
- **Date**: 2026-12-27
- **Deciders**: URE Architecture Maintainers

## Context

Many backup and workflow tools blur the line between local filesystem atomicity, database snapshot consistency, and distributed external side effects—leading engineering teams to assume impossible "universal ACID rollback" across unrelated microservices, cloud APIs, and cross-mount filesystems.

## Decision

Enforce and document **explicit, honest consistency boundaries** across every URE layer and documentation guide:

1. **Same-Filesystem Local Files**: Atomic per-file swap from `<storage>/staging/<op_id>/` following full staged verification.
2. **Cross-Device Local Mounts (`EXDEV`)**: Explicitly classified as journaled copy-verify-replace, crash-recoverable via WAIJ + `ure doctor --heal` rather than kernel-atomic rename.
3. **Databases (`sqlite` / `postgres`)**: Explicitly scoped as **point-in-time consistent snapshots** (with SQLite `PRAGMA integrity_check` verification and PostgreSQL logical dump/restore), *not* continuous physical WAL PITR or retroactive reversal of downstream replicas.
4. **External Side Effects (HTTP APIs, webhooks, payments, emails)**: Explicitly excluded from filesystem rollback promises and modeled solely through **Distributed Sagas & Idempotent Compensating Transactions** (`ADR-009`).
5. **Single-Host Metadata Scope (`v0.1.0`)**: Explicitly declare SQLite WAL (`metadata.db`) as single-host/single-writer via `workspace.lock`; do not support NFS/SMB shared concurrent writes to `metadata.db`.

## Alternatives Considered

- **Global two-phase commit (2PC) coordinator across HTTP/DB resources**: Rejected—external SaaS APIs do not support XA/2PC prepare locks, and blocking locks harm availability across network partitions.
- **Marketing "universal instant rollback" without caveats**: Rejected—violates URE's reliability-first engineering mandate.

## Consequences

### Positive
- Operators design accurate disaster-recovery topologies, pairing URE with physical DB replication or S3 Object Lock where needed.
- Prevents dangerous misuse (e.g., mounting `.ure/metadata.db` over NFS across multiple writers).

### Negative
- Requires clear operational guidance rather than one-sentence oversimplified claims.
