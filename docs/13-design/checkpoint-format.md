# Checkpoint & CAS Object Format Specification

This specification defines how checkpoints are chunked, compressed, optionally encrypted, and persisted inside `<storage>/objects/<algo>/<2hex>/<2hex>/<digest>`.

## 1. Content-Addressed Object Path Mapping

Given a self-describing digest `<algo>:<hex>`:

```text
Digest: sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
Path:   <storage>/objects/sha256/e3/b0/e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
```

Algorithm directory values in v1:
- `sha256` (64 lowercase hex chars)
- `blake2b-256` (64 lowercase hex chars)

Two-level hex sharding (`<2hex>/<2hex>/`) yields `65,536` leaf buckets per algorithm.

## 2. FastCDC Chunking Parameters

| File Size | Strategy |
| --- | --- |
| `0` bytes | Empty entry recorded in manifest (no chunk blob read required) |
| `< 64 KiB` | Single whole-file chunk (avoids splitting overhead) |
| `>= 64 KiB` | Rolling **Gear-hash FastCDC**: `min = 16 KiB`, `avg = 64 KiB`, `max = 256 KiB` |

For any file split into `N` chunks `c_0 .. c_{N-1}`:
- `sum(len(c_i)) == file.size`
- `c_i.offset == sum(len(c_0 .. c_{i-1}))`
- Plaintext concatenation reconstructs the exact original byte stream bit-for-bit.

## 3. Object Encoding Pipeline

Each stored CAS chunk undergoes:

```text
plaintext_bytes
   -> optional Zstandard compression (flag recorded in object header; bypassed if compressed >= plaintext)
   -> optional Envelope AEAD encryption (aes-256-gcm | xchacha20-poly1305)
   -> atomic temp write + fsync + rename
```

### Envelope AEAD Object Structure (Logical Layout)

When `cipher != "none"`:

| Segment | Purpose |
| --- | --- |
| **Header / Metadata** | Format version, cipher suite ID, compression flag, KDF identifier & Argon2id salt/params (when passphrase-derived) |
| **Key Wrap Nonce + Wrapped DEK** | Random per-object 256-bit DEK sealed under external KEK with AAD binding object ID & type |
| **Payload Nonce + Ciphertext + Auth Tag** | (Optionally compressed) chunk bytes sealed under the DEK with AAD binding object ID & type |

Reading a chunk reverses the pipeline deterministically:
1. Parse header and validate cipher matches expected suite.
2. Unwrap DEK using KEK + AAD; any wrong key or header tamper fails closed (`ERR_CRYPTO`, exit `4`).
3. Decrypt & authenticate payload using DEK + AAD (`ERR_CRYPTO`, exit `4`).
4. Decompress via Zstd if compression flag is set.
5. Hash reconstructed plaintext using `<algo>` and assert exact match against expected `<digest>` (`ERR_INTEGRITY`, exit `4`).

## 4. Atomicity & Deduplication Guarantees

- Identical plaintext chunks produce identical `<algo>:<hex>` paths; existing objects are never overwritten.
- Partial/crashed writes reside solely in temporary files until `fsync` + `rename` succeeds.
- Deleted checkpoints never unlink objects directly; only mark-and-sweep `ure gc` removes blobs absent from all surviving manifests and active WAIJ journals.
