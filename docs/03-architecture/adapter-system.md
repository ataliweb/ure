# Adapter System

URE decouples the core checkpoint and recovery orchestrator from concrete resource types through well-defined Go interfaces (`ResourceAdapter`, `MetadataStore`, `ObjectStore`, and `HealthProbe`).

## Adapter Taxonomy

```mermaid
flowchart TB
    ORC["Core Checkpoint & Recovery Orchestrator"]

    subgraph ResourceAdapters["Resource Adapters (kind)"]
        FILE["file (single regular file)"]
        DIR["directory (recursive tree + excludes)"]
        SQLITE["sqlite (online snapshot + integrity_check)"]
        PG["postgres (logical dump/restore via DSN)"]
        CUSTOM["custom (extensible logical descriptor)"]
    end

    subgraph StorageAdapters["Storage Backends"]
        LOCAL_CAS["Local Sharded FS CAS"]
        S3_CAS["S3-Compatible Object Store (SigV4)"]
        SQLITE_META["SQLite WAL Metadata (metadata.db)"]
        PG_META["PostgreSQL Metadata (fleet roadmap)"]
    end

    ORC --> ResourceAdapters
    ORC --> StorageAdapters
```

## Registered Resource Adapter Contracts

Every resource registered via `ure resource add --id <id> --kind <kind> --path <path> [--exclude <glob>...] [--dsn <dsn>]` exposes four core lifecycle operations to the orchestrator:

| Lifecycle Phase | Responsibility |
| --- | --- |
| **Validate** | Confirm canonical path exists (or DSN parses cleanly), reject traversal/outside roots, compile exclude globs |
| **Capture (Snapshot)** | Produce a consistent, streamable representation (files, online SQLite snapshot, logical DB dump) with deterministic relative keys |
| **Verify / Rehearse** | Validate restored bytes into an isolated sandbox (e.g., `PRAGMA integrity_check` for SQLite) without modifying live targets |
| **Stage & Swap (Restore)** | Materialize verified artifacts in `<storage>/staging/<op_id>/`, enforce confinement, swap safely, and preserve rollback capability |

## Built-In Resource Kinds (`v0.1.0`)

### `file`
Captures a single regular file with metadata (size, POSIX mode bits, mtime, Shannon entropy `H`). Symlinks pointing outside the registered root are rejected.

### `directory`
Recursively traverses a directory tree using deterministic sorted paths, honoring repeatable `--exclude <glob>` patterns (e.g., `*.tmp`, `node_modules/**`, `.git/**`). Skips sockets, FIFOs, and device nodes safely.

### `sqlite`
Captures point-in-time consistent SQLite database snapshots safely even while readers are active (avoiding raw naive copy of a mid-checkpoint `.db` + `-wal` pair). The source file is never modified, and a database that cannot be read consistently (for example because another process holds it locked) makes the checkpoint fail instead of being copied raw. During rehearsal, executes `PRAGMA integrity_check` against the staged copy.

### `postgres`
Accepts `--dsn <dsn>` alongside a logical path descriptor. Reads rows and sequence values in one `repeatable read` transaction over the pure-Go `pgx/v5` driver; `pg_dump` and `psql` are not used. The schema itself is not captured. Test in staging first. See [PostgreSQL Integration](../06-integrations/postgresql.md).

### `custom`
Allows applications and SDKs to register logical resource descriptors whose payloads are materialized as files or handled alongside Saga compensations.

## Security Rules for All Adapters

1. **No Arbitrary Execution**: Adapters must never execute code or scripts stored inside a checkpoint manifest or restored file payload.
2. **Path Confinement**: Every relative entry path emitted by an adapter is verified with canonical root prefix checks so restoration cannot escape the registered target directory (`../../etc/passwd`).
3. **Secret Redaction**: Connection strings (`--dsn`) are masked when emitted in logs, `ure resource list`, and audit exports.
4. **Deterministic Ordering**: Adapters must emit resource entries in stable lexicographical order so Merkle roots remain reproducible across OSes.

## Adding New Adapters

See [`docs/10-development/adding-adapters.md`](../10-development/adding-adapters.md) for the step-by-step interface contract and adversarial test requirements.
