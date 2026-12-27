# Checkpoint Engine

The Checkpoint Engine turns registered application resources into immutable, deduplicated, compressed, optionally encrypted, and cryptographically sealed Merkle-DAG snapshots.

## Design Goals

1. **Eliminate Large-File Amplification**: A 1-byte edit inside a 2 GiB database or asset file should only store the modified chunk(s), not re-duplicate the entire file.
2. **Bounded Memory**: Files of arbitrary size stream through fixed `O(chunk_size)` buffers.
3. **Deterministic Content Addressing**: Identical logical data captured twice produces identical chunk digests and `O(1)` CAS deduplication hits.
4. **Canonical Merkle Sealing**: Manifest ordering is strictly deterministic so independent engines compute identical Merkle roots.

## Gear-Hash FastCDC Chunking

Files smaller than `64 KiB` are stored as a single chunk blob, avoiding unnecessary splitting overhead. Files `>= 64 KiB` pass through a rolling **Gear-hash FastCDC** chunker:

| Parameter | Target Value | Purpose |
| --- | --- | --- |
| Minimum chunk size | `16 KiB` | Prevents pathological micro-chunk explosion and metadata bloat |
| Average chunk size | `64 KiB` | Balances deduplication granularity with manifest size |
| Maximum chunk size | `256 KiB` | Guarantees bounded chunk buffers and upper-bound blast amplification |
| Split function | Gear rolling hash + normalized mask | Content-defined boundaries immune to byte-shift misalignment |

Why FastCDC over fixed-size blocks? Inserting 10 bytes at offset 0 shifts every subsequent fixed-size block boundary, destroying deduplication (`0%` savings). Gear-hash FastCDC re-synchronizes at the next content-defined cut point—leaving nearly all downstream chunks unchanged.

## Storage Pipeline per Chunk

```mermaid
flowchart LR
    RAW["Raw File Stream"] --> CDC["FastCDC Splitter (16K..256K, avg 64K)"]
    CDC --> HASH_PT["Plaintext Digest (sha256 / blake2b-256)"]
    HASH_PT --> EXISTS{"Digest in CAS?"}
    EXISTS -->|"Yes (Deduplicated)"| REF["Reference Existing Chunk"]
    EXISTS -->|"No"| COMP["Optional Zstd Compress (skip if incompressible)"]
    COMP --> ENC["Optional Envelope AEAD (AES-256-GCM / XChaCha20-Poly1305)"]
    ENC --> WRITE["Atomic Temp Write -> fsync -> Rename into objects/<algo>/<2hex>/<2hex>/<digest>"]
    WRITE --> REF
```

Key correctness rules:
- **Content Address = Plaintext Hash**: Deduplication keys derive from the uncompressed plaintext chunk digest (or keyed domain-separated construction where configured; see [Cryptographic Design](../08-security/cryptographic-design.md)) so lookup avoids redundant decompression.
- **Compression Bypass for Incompressible Data**: When Zstandard output is not smaller than input (e.g., already-compressed PNG/ZIP/encrypted data), raw bytes are stored uncompressed with the chunk header flagged accordingly.
- **Atomic Chunk Persistence**: Chunks are written to a temp file within the target shard directory, flushed (`fsync`), and atomically renamed to `<storage>/objects/<algo>/<2hex>/<2hex>/<digest>`.

## Canonical Merkle Manifest Assembly

Once all registered resources are chunked:
1. File entries are sorted lexicographically by `(resource_id, normalized_relative_path)`.
2. Each file entry records relative path, file size, POSIX mode bits, modification time, entropy score `H`, whole-file digest, and ordered chunk descriptors (`offset`, `length`, `digest`).
3. Resource entries are hashed into a deterministic Merkle root using the workspace hash algorithm (`sha256` or `blake2b-256`).
4. The manifest is serialized canonically to `<storage>/manifests/<checkpoint_id>.json` via temp-write + `fsync` + atomic rename.
5. If `--sign-key` is supplied, a detached Ed25519 signature is written to `<storage>/manifests/<checkpoint_id>.sig`.
6. Finally, metadata rows (label, tags, parent ID, WORM expiry, byte stats, Merkle root) are committed inside a single SQLite WAL transaction in `metadata.db`.

A checkpoint is visible in `ure checkpoint list` **only after** step 6 commits cleanly. Crashes prior to step 6 leave harmless unreferenced chunks reclaimed later by `ure gc`.

## Incremental Lineages & Structural Diffs

Supplying `--parent <id>` links the new checkpoint to its predecessor for audit lineage and accelerated comparison. Because all checkpoints share the global CAS pool, deduplication happens automatically **even without `--parent`**.

`ure checkpoint diff <base-id> <target-id|working>` compares sorted manifest entry maps in linear time over changed paths, computing:
- `added`, `modified`, `deleted` path lists
- Logical byte delta
- Shannon entropy delta (`ΔH`) for ransomware/anomaly inspection

## Mark-and-Sweep Garbage Collection (`ure gc`)

Deleting a checkpoint removes its manifest and metadata record (unless blocked by a WORM lock or retention policy). Physical chunk blobs are reclaimed safely via `ure gc`:
1. Acquire exclusive `workspace.lock`.
2. **Mark phase**: Walk every surviving manifest (and any active WAIJ journal / pinned safety checkpoint reference) to build the live digest set.
3. **Sweep phase**: Remove CAS object files whose digests are absent from the live set (dry-run mode `--dry-run` prints reclaimable counts and bytes without deleting).

See also: [Checkpoint Format](../13-design/checkpoint-format.md) and [ADR-003](../13-design/architecture-decisions/ADR-003-fastcdc-merkle-content-addressed-storage.md).
