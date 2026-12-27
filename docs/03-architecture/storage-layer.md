# Storage Layer

URE deliberately separates **mutable transactional metadata** from **immutable content-addressed object blobs**, keeping query latency fast while ensuring object stores can be backed up, mirrored, or replicated to S3-compatible Object Lock buckets cleanly.

## Canonical `<storage>` Directory Layout

Every URE workspace resides under `<storage>` (default `./.ure`, override via `--storage` or `URE_STORAGE`):

```text
.ure/
├── config.json                              # Workspace settings (hash, cipher, compression, policy)
├── api.token                                # 0600 auto-generated 256-bit hex Bearer token (ure serve)
├── workspace.lock                           # Atomic exclusive lockfile (PID + timestamp)
├── metadata.db                              # SQLite WAL metadata & audit database
├── metadata.db-wal                          # SQLite Write-Ahead Log (when active)
├── metadata.db-shm                          # SQLite shared memory index (when active)
├── objects/                                 # Immutable Content-Addressed Storage (CAS)
│   └── sha256/                              # Algorithm shard directory (sha256 | blake2b-256)
│       └── e3/                              # First 2 hex chars of digest
│           └── b0/                          # Next 2 hex chars of digest
│               └── e3b0c442...              # Compressed (& optionally AEAD-encrypted) chunk blob
├── manifests/                               # Sealed canonical JSON Merkle manifests
│   ├── chk_01JXYZ...json                    # Immutable checkpoint manifest
│   └── chk_01JXYZ...sig                     # Optional detached Ed25519 signature
├── staging/                                 # Two-phase recovery staging workspace
│   └── <op_id>/                             # Isolated extraction tree removed on commit/abort
├── journal/                                 # Write-Ahead Intent Journal (WAIJ)
│   └── <op_id>.json                         # Durable recovery state record
└── keys/                                    # Local signing key directory (ure keygen)
    ├── ed25519.key                          # Private key (0600 — keep secret!)
    └── ed25519.pub                          # Public verification key
```

## Two-Level Sharded CAS (`objects/<algo>/<2hex>/<2hex>/<digest>`)

Placing millions of files inside a single flat directory degrades POSIX `ext4`/`xfs`, APFS, and Windows NTFS directory lookup performance. Two-level hex prefix sharding distributes digests uniformly across `256 x 256 = 65,536` buckets while preserving O(1) deterministic path computation directly from the digest.

Prefixing the top directory with `<algo>` (`sha256/` or `blake2b-256/`) guarantees zero namespace collision if a repository migrates or verifies checkpoints created under different hash algorithms.

## Metadata Store (`metadata.db` — SQLite WAL)

URE uses `modernc.org/sqlite` (pure-Go, zero-CGO) configured with:
- `PRAGMA journal_mode = WAL;` (concurrent readers alongside single writer)
- `PRAGMA foreign_keys = ON;`
- `PRAGMA synchronous = NORMAL` or `FULL` (durability-critical commits)
- `busy_timeout` to gracefully absorb brief concurrent read/write contention

Logical tables in `metadata.db`:
- `resources`: Registered explicit resource definitions (`id`, `kind`, `path`, `excludes`, `dsn`, timestamps).
- `checkpoints`: Sealed snapshot index (`id`, `parent_id`, `label`, `tags_json`, `merkle_root`, `hash_algo`, `cipher`, `compression`, `signed`, `worm_until`, `logical_bytes`, `stored_bytes`, `chunk_count`, `created_at`).
- `history`: Recovery, rehearsal, GC, and mutation history entries linked to operation IDs.
- `transactions`: Saga transaction state (`id`, `label`, `idempotency_key`, `baseline_checkpoint_id`, `status`, timestamps).
- `compensations`: Ordered Saga compensation definitions (`tx_id`, `seq`, `name`, `kind`, `target`, `method`, `payload`, `status`).
- `policy`: Active policy-as-code settings (`require_approval`, `max_recoveries_per_hour`, `retain_count`, `retain_max_age_hours`, `require_signed`, `max_entropy_delta`, `immutable_globs`).
- `audit_log`: Append-only hash-chained ledger (`seq`, `timestamp`, `action`, `prev_hash`, `entry_hash`, `payload_json`).

## Durability & fsync Semantics

1. **Chunks**: Write -> flush/`fsync` -> atomic rename into shard bucket.
2. **Manifests**: Write canonical JSON -> `fsync` -> atomic rename into `manifests/`.
3. **WAIJ Journal**: Write JSON -> `fsync` -> atomic rename into `journal/<op_id>.json` before every phase transition.
4. **Metadata**: ACID SQLite WAL transaction commit.

## Storage Sizing & Disk-Full Handling

Because recovery stages full replacement files in `<storage>/staging/<op_id>/` prior to swapping, maintain free disk space on the `<storage>` mount at least equal to:

```text
free_space >= (largest_single_recovery_set_bytes) + (safety_headroom_20%)
```

If disk exhaustion interrupts staging, live targets remain untouched and `ure doctor --heal` reclaims the partial staging tree.

## Remote S3-Compatible Replication

Because `objects/` is purely immutable and self-addressed, chunks and manifests map cleanly onto AWS S3, MinIO, Cloudflare R2, and Ceph RGW key prefixes (`objects/<algo>/<2hex>/<2hex>/<digest>`). See [S3-Compatible Storage](../06-integrations/s3-compatible-storage.md) for bucket policy and Object Lock recommendations.
