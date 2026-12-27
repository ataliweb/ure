# ADR-006: Atomic Checkpoint Commit and Merkle Sealing

- **Status**: Accepted
- **Date**: 2026-12-27
- **Deciders**: URE Architecture Maintainers

## Context

If a process crashes (`SIGKILL`, power loss, disk full) halfway through capturing a checkpoint, a naive engine could leave a visible half-written snapshot in `checkpoint list`. Restoring from that incomplete checkpoint would silently drop files or fail mid-outage.

## Decision

Enforce a strict **Bottom-Up Atomic Sealing Order** for every checkpoint creation:

1. **Chunk Persistence**: Write each new FastCDC chunk to a temp file inside its shard bucket -> `fsync` -> atomic `rename` to `objects/<algo>/<2hex>/<2hex>/<digest>`.
2. **Merkle Root Computation**: Sort all resources, normalized relative paths, and ascending chunk offsets canonically, then compute `merkle_root` over the ordered descriptors.
3. **Manifest Sealing**: Serialize canonical JSON to a temp file inside `<storage>/manifests/` -> `fsync` -> atomic `rename` to `<checkpoint_id>.json`.
4. **Optional Signature Sealing**: If `--sign-key` is supplied, sign the exact raw bytes of `<checkpoint_id>.json` with Ed25519 and atomically write `<checkpoint_id>.sig`.
5. **Visibility Commit**: Insert the checkpoint index row (and hash-chained audit ledger entry) in a **single ACID SQLite WAL transaction** in `metadata.db`.

Only step 5 makes the checkpoint visible to `ure checkpoint list` and `ure recovery execute`.

## Alternatives Considered

- **Register checkpoint row first, populate chunks asynchronously**: Rejected—exposes unrecoverable dangling checkpoints on crash and races with `ure gc`.
- **In-place manifest appending as files are scanned**: Rejected—breaks canonical sorting, Merkle root determinism, and atomic Ed25519 signing.

## Consequences

### Positive
- Crash at any point prior to step 5 leaves zero corrupt/visible checkpoints.
- Any orphaned CAS chunks written before a crash are safely reclaimed later by `ure gc`.
- Detached Ed25519 signature transitively covers every file path, mode, and chunk digest via the Merkle root.

### Negative
- Large checkpoints hold manifest assembly metadata in memory until sealing (compact metadata per chunk, not file payload bytes).
- Extra `fsync` barriers trade minor write latency for crash-consistency guarantees.
