# Performance Tuning & Benchmarking

Universal Recovery Engine (URE) avoids fabricated synthetic benchmark numbers. Measure performance directly on your exact hardware, CPU crypto extensions, filesystem, and workload compressibility.

## Reproducible Benchmarking Command

```bash
go test -bench=. -benchmem ./...
```

Always record these host details alongside any measured throughput (MB/s), deduplication ratio, or RTO figure:
- CPU model & core count (and presence of AES-NI / SHA-NI / ARMv8 Crypto extensions)
- RAM size & type
- Disk type (NVMe SSD / SATA SSD / HDD / network volume) & filesystem (`ext4`, `xfs`, `APFS`, `NTFS`)
- OS & Go version (`go version`)
- Dataset profile (small text files vs. large incompressible binaries vs. SQLite pages)
- Active `hash`, `cipher`, and `compression` settings

## Architectural Performance Knobs

| Knob | Low-Latency / Fast CPU | Storage-Constrained / WAN Sync | Notes |
| --- | --- | --- | --- |
| `--hash` | `blake2b-256` (on CPUs without SHA-NI) or `sha256` (with SHA-NI) | `sha256` (standard compliance) | Both emit 256-bit digests |
| `--cipher` | `none` (if disk already encrypted via LUKS/FileVault/BitLocker) or `aes-256-gcm` (AES-NI) | `xchacha20-poly1305` (fast software + 192-bit nonce) | Never disable encryption if chunks replicate to untrusted object stores |
| `--compression` | `none` (already-compressed media/archives) | `zstd` (default; great ratio on text/JSON/SQL) | URE skips storing compressed output when incompressible |
| `--exclude` | Exclude `node_modules/**`, `.git/**`, build caches, temp files | Same | Largest real-world speedup for checkpointing & diffing |
| Storage mount | Fast local disk | Any mount + async S3 sync | Files are always copied next to their target, so the same mount brings no shortcut |

## Tuning Checklist for High-Throughput Workloads

1. **Exclude What You Do Not Need**: Scanning 100,000 tiny `node_modules` files dominates directory-walk latency far more than FastCDC hashing. Add targeted `--exclude` globs.
2. **Keep `<storage>` on Fast Local NVMe**: SQLite WAL commits and `fsync` per chunk/journal benefit directly from low NVMe write latency.
3. **Prefer `ure serve` Over Repeated CLI Spawns**: When invoking frequent checkpoints/status checks from Python, Node.js, or PHP, HTTP REST v1 transport eliminates subprocess startup overhead.
4. **Separate Hot Workspaces**: Rather than registering unrelated terabyte archives alongside small critical config trees in one workspace, group resources by coupled recovery domain (same RTO/RPO and retention tier).
5. **Windows AV Exclusions**: Real-time antivirus hooks scanning tens of thousands of newly created staging/CAS temp files add substantial I/O latency on Windows. Evaluate policy-approved exclusions carefully only if required for measured SLAs.

## Memory Footprint Characteristics

- FastCDC processes files incrementally in bounded `O(chunk_size)` streaming buffers (`16 KiB`–`256 KiB`, avg `64 KiB`).
- Multi-gigabyte files do **not** require loading the entire file into RAM during checkpointing, verification, or recovery staging.

## See Also

- [Limitations](../01-overview/limitations.md)
- [ADR-003 FastCDC Merkle CAS](../13-design/architecture-decisions/ADR-003-fastcdc-merkle-content-addressed-storage.md)
- [ADR-004 Cryptographic Hash Agility](../13-design/architecture-decisions/ADR-004-cryptographic-hash-agility-sha256-blake2b.md)
