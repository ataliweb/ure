# Incremental Recovery & Deduplication

Unlike legacy tar-based backup chains—where losing a single intermediate "delta" tarball renders every subsequent incremental backup unreadable—URE stores **self-contained Merkle manifests backed by global FastCDC Content-Addressed Storage (CAS)**.

## Why `--parent` Never Creates Fragile Chains

```mermaid
flowchart TB
    C1["Checkpoint C1 (manifest c1.json)"]
    C2["Checkpoint C2 (parent=C1, manifest c2.json)"]
    C3["Checkpoint C3 (parent=C2, manifest c3.json)"]

    K1["Chunk A (shared)"]
    K2["Chunk B (C1 only)"]
    K3["Chunk C (C2 & C3)"]
    K4["Chunk D (C3 only)"]

    C1 --> K1 & K2
    C2 --> K1 & K3
    C3 --> K1 & K3 & K4
```

Key consequence: **Deleting `C1` or `C2` never breaks `C3`!**
- Each manifest explicitly lists the full ordered chunk digest map for every file in that snapshot.
- `ure gc` marks every chunk referenced by **any surviving manifest** (or active WAIJ journal) before sweeping unreferenced chunks.
- Therefore, recovering to `C3` requires only `c3.json` and its directly referenced blobs—zero multi-hop patch replay.

## FastCDC Byte-Shift Resistance

If a 10 GiB database dump or log-adjacent archive receives a 128-byte insertion near the beginning, Gear-hash FastCDC re-synchronizes at the next content-defined cut point (`16 KiB`–`256 KiB`, avg `64 KiB`). Only the modified region generates new CAS chunks; all downstream unchanged chunks hit existing objects in `O(1)` lookup time.

## Fast Structural Diffs

Compare any checkpoint against another checkpoint or live working files:

```bash
ure checkpoint diff <base_id> <target_id>
ure checkpoint diff <base_id> working --json
```

Diffing reveals added, modified, and deleted paths, logical byte deltas, and Shannon entropy changes (`ΔH`), helping operators validate the minimal blast radius before running `ure recovery execute`.

## See Also

- [Checkpoint Engine](../03-architecture/checkpoint-engine.md)
- [ADR-003 FastCDC Merkle CAS](../13-design/architecture-decisions/ADR-003-fastcdc-merkle-content-addressed-storage.md)
