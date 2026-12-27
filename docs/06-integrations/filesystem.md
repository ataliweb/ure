# Filesystem Integration

The `file` and `directory` resource adapters provide deterministic capture, exclusion filtering, metadata preservation, canonical path confinement, and crash-safe two-phase restoration across Linux (`ext4`/`xfs`/`btrfs`), macOS (`APFS`), and Windows (`NTFS`).

## Registering Files & Directories

```bash
# Single critical file
ure resource add --id nginx-conf --kind file --path /etc/nginx/nginx.conf

# Directory tree with repeatable glob exclusions
ure resource add \
  --id app-config \
  --kind directory \
  --path ./config \
  --exclude "*.tmp" \
  --exclude "*.swp" \
  --exclude "cache/**"
```

## Path Confinement & Symlink Rules

To prevent **Zip-Slip / path-traversal attacks** during restoration:
- Every manifest path must resolve strictly beneath the registered resource root (`filepath.Clean` + relative prefix check).
- `..` parent traversal segments, null bytes, and cross-root absolute paths fail closed with exit code `4` (`ERR_INTEGRITY`) or `5` (`ERR_POLICY`).
- Symlinks pointing outside the registered root are rejected rather than followed or recreated as escape vectors.

## Metadata Preservation

URE records and restores:
- Normalized relative path (POSIX `/` separators inside manifests for cross-OS consistency)
- File byte length
- Permission mode bits (applied best-effort according to OS semantics; Windows ACLs are governed by parent directory inheritance)
- Modification timestamp (`mtime`)
- Shannon entropy (`H`, in bits/byte `0.0..8.0`) used for diffing and ransomware spike checks

Restored files are **never** executed automatically, regardless of executable mode bits.

## Same-Filesystem vs. Cross-Device Swaps

| Topology | Phase 2 Swap Strategy | Performance & Crash Profile |
| --- | --- | --- |
| `<storage>` on same mount as target | Atomic OS rename from `<storage>/staging/<op_id>/` | Fastest; single metadata op per file; atomic visibility |
| `<storage>` on different mount (`EXDEV`) | Journaled copy -> verify -> replace | Higher write amplification; safe via WAIJ + `ure doctor --heal` |

## Platform Nuances

- **Windows NTFS**: Ensure no running service holds exclusive open handles to files targeted by `ure recovery execute`. Case-only renames may conflict with existing filenames on NTFS and default case-insensitive APFS.
- **Large Directories**: Exclude transient runtime artifacts (`node_modules/**`, `.venv/**`, `tmp/**`, `*.log`) to keep FastCDC scanning fast and manifests compact.
- **Special Files**: Sockets, named pipes/FIFOs, and block/char device nodes are ignored safely.

## See Also

- [Secure Restoration](../08-security/secure-restoration.md)
- [Storage Layer](../03-architecture/storage-layer.md)
