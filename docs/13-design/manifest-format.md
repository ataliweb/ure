# Manifest Format Specification

Every sealed checkpoint produces an immutable canonical JSON manifest stored at `<storage>/manifests/<checkpoint_id>.json`, optionally paired with a detached Ed25519 signature at `<storage>/manifests/<checkpoint_id>.sig`.

## 1. Canonicalization Rules

To guarantee deterministic Merkle roots and reproducible Ed25519 signatures across OSes and independent engine implementations:

1. UTF-8 encoded JSON with deterministic struct/key ordering.
2. Relative paths normalized to forward slashes (`/`) with no leading `./`, no leading `/`, and **zero `..` segments**.
3. Resource entries sorted lexicographically by `id`.
4. File entries within each resource sorted lexicographically by normalized `rel_path`.
5. Chunk references sorted strictly by ascending byte `offset`.
6. Tag maps serialized in sorted key order.
7. Timestamps formatted strictly in UTC **RFC 3339**.
8. **Zero executable hooks**: Manifests contain purely declarative state descriptors—never shell commands, scripts, or post-restore probes.

## 2. Logical Schema Structure

Representative manifest structure (conceptual v1 shape):

```json
{
  "schema_version": 1,
  "id": "chk-20261227T000000Z-a1b2c3d4",
  "label": "baseline-v1",
  "tags": {
    "env": "prod",
    "release": "1.0.0"
  },
  "created_at": "2026-12-27T00:00:00Z",
  "hash_algo": "sha256",
  "cipher": "aes-256-gcm",
  "compression": "zstd",
  "merkle_root": "sha256:<64-lowercase-hex>",
  "logical_bytes": 124,
  "stored_bytes": 118,
  "dedup_ratio": 1.05,
  "file_count": 1,
  "chunk_count": 1,
  "avg_entropy": 4.38,
  "worm_retain_until": "2026-12-28T00:00:00Z",
  "resources": [
    {
      "id": "app-config",
      "kind": "directory",
      "root_path": "/srv/app/config",
      "files": [
        {
          "rel_path": "app.json",
          "size": 124,
          "mode": 420,
          "mod_time_nano": 1798329300000000000,
          "content_digest": "sha256:<64-lowercase-hex>",
          "entropy": 4.38,
          "chunks": [
            {
              "index": 0,
              "offset": 0,
              "size": 124,
              "digest": "sha256:<64-lowercase-hex>"
            }
          ]
        }
      ]
    }
  ]
}
```

Symlinks carry `is_symlink` and `symlink_target` instead of chunks.

## 3. Detached Signature (`.sig`)

When `--sign-key <path>` is passed to `ure checkpoint create`:
- URE signs the **exact raw bytes** of `<storage>/manifests/<checkpoint_id>.json` using Ed25519 (`crypto/ed25519.Sign`).
- Stores the detached signature (hex) at `<storage>/manifests/<checkpoint_id>.sig`.
- Verification reads the raw manifest bytes unmodified and runs `crypto/ed25519.Verify(pubKey, manifestBytes, sigBytes)`.
- Re-formatting, whitespace changes, or reordering keys invalidates `.sig` immediately (exit code `4`, `ERR_SIGNATURE`).

## 4. Security Validation Rules on Parse

Before staging any entry from a manifest:
1. Validate `schema_version` is supported (`1`).
2. Recompute `merkle_root` over sorted resources/files/chunks; mismatch -> exit `4`.
3. If `require_signed=true` or `--pub-key` supplied, verify `.sig` exists and passes Ed25519 verification -> exit `4`.
4. Reject any file `path` that is absolute, contains `\0`, contains `..` segments, or escapes the target resource root after cleaning.
5. Reject chunk lists with overlapping offsets, negative lengths, or `sum(length) != file.size`.
6. Reject symlink targets escaping the registered resource root.
