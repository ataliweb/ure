# ADR-005: Separated Metadata and CAS Object Storage

- **Status**: Accepted
- **Date**: 2026-12-27
- **Deciders**: URE Architecture Maintainers

## Context

Bundling checkpoint metadata, audit trails, and raw multi-gigabyte chunk blobs inside a single monolithic SQLite database file causes massive WAL bloat, slow `VACUUM` reclamation, fragile backups, and prevents syncing immutable chunks directly to S3-compatible Object Lock buckets. Conversely, keeping zero index database and scanning millions of JSON/chunk files on every `ure checkpoint list` degrades latency sharply.

## Decision

Strictly separate **mutable transactional metadata** from **immutable Content-Addressed Storage (CAS) objects**:

- **Metadata Store (`<storage>/metadata.db`, SQLite WAL via `modernc.org/sqlite`)**: Stores `resources`, `checkpoints` index rows, `history`, `transactions`, `compensations`, `policy`, and the hash-chained `audit`.
- **Immutable Object Store (`<storage>/objects/<algo>/<2hex>/<2hex>/<digest>`)**: Stores deduplicated, optionally compressed and AEAD-encrypted chunk blobs, sharded across `256 x 256 = 65,536` leaf buckets.
- **Immutable Manifests (`<storage>/manifests/<checkpoint_id>.json` + `.sig`)**: Canonical self-contained Merkle snapshots that hold everything needed to rebuild the files. The index in `metadata.db` is still required to use them: `v0.1.0` has no command that rebuilds it from manifests, so back it up too.

## Alternatives Considered

- **Single SQLite BLOB database**: Rejected—poor large-object vacuuming, single-file corruption blast radius, incompatible with S3 Object Lock per-object immutability.
- **Pure filesystem with no database index**: Rejected—poor query performance for tags, history limits, Saga state transitions, and transactional audit-chain sequencing.
- **Embedded KV store (`bbolt`/`Badger`)**: Viable alternative, but SQLite WAL offers standard relational foreign keys, ACID SQL inspection via `sqlite3 ?mode=ro`, and broad tooling familiarity.

## Consequences

### Positive
- Fast `O(index)` operational queries (`status`, `checkpoint list`, `audit verify`) without reading chunk blobs.
- Seamless off-host replication of immutable `objects/` and `manifests/` to AWS S3, MinIO, Cloudflare R2, or Ceph RGW with Object Lock.
- Two-level sharding prevents single-directory slowdown on POSIX and NTFS filesystems.

### Negative
- Requires coordinating commits carefully: objects and manifests must be durably written and `fsync`ed **before** committing the `checkpoints` row inside `metadata.db`.
- `ure gc` must perform mark-and-sweep across manifests and active journals rather than relying on SQLite `DELETE` alone.
- `metadata.db` is single-host SQLite WAL in `v0.1.0`; multi-node concurrent writers require the future PostgreSQL metadata backend.
