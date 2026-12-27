# ADR-003: FastCDC Merkle Content-Addressed Storage

- **Status**: Accepted
- **Date**: 2026-12-27
- **Deciders**: URE Architecture Maintainers

## Context

In early v1.0 drafts, whole-file SHA-256 content addressing caused **100% storage amplification** when a single byte changed inside a multi-gigabyte SQLite database, logical PostgreSQL dump, or binary asset. Fixed-size block chunking (e.g., 64 KiB slices) solves in-place overwrites but collapses to near-0% deduplication after even a 1-byte insertion or deletion at offset 0 due to boundary shifting.

## Decision

Adopt **Hybrid Gear-Hash FastCDC Content-Defined Chunking + Merkle-DAG Manifests**:

- **Small files (`< 64 KiB`)**: Stored as a single chunk blob (no splitting overhead).
- **Large files (`>= 64 KiB`)**: Split via rolling Gear-hash FastCDC with parameters:
  - `min_chunk_size = 16 KiB`
  - `avg_chunk_size = 64 KiB`
  - `max_chunk_size = 256 KiB`
- **Compression**: Optional streaming Zstandard (`zstd`) applied per chunk (automatically bypassed when output does not shrink).
- **Global Deduplication**: Chunks stored once at `objects/<algo>/<2hex>/<2hex>/<digest>` regardless of resource ID, path, or `--parent` lineage.
- **Self-Contained Merkle Manifests**: Every manifest enumerates the exact ordered chunk list per file so deleting an older checkpoint never corrupts newer ones.

## Alternatives Considered

- **Whole-file hashing**: Rejected due to severe amplification on databases and large files.
- **Fixed-size 64 KiB chunks**: Rejected due to boundary-shift sensitivity on byte insertions/deletions.
- **Rabin fingerprint CDC**: Effective, but Gear-hash FastCDC achieves comparable deduplication quality with simpler, faster rolling integer math and normalized chunk-size distributions.
- **Delta-patch chains (binary `xdelta`/`bsdiff` against parent)**: Rejected—creates fragile multi-hop restore chains where losing one intermediate backup breaks all descendants.

## Consequences

### Positive
- Byte-shift resistant deduplication for databases, dumps, and mutable large files.
- Bounded constant streaming memory (`O(max_chunk_size)` = 256 KiB buffer scale).
- Instant random/independent restoration from any surviving checkpoint manifest.

### Negative
- Manifests for multi-gigabyte files hold more chunk metadata entries than whole-file manifests (typically `< 0.2%` metadata overhead at 64 KiB average chunks).
- Chunker parameters must remain versioned inside protocol specifications to ensure reproducible deduplication across engines.
