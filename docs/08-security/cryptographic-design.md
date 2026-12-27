# Cryptographic Design

URE relies exclusively on standard, peer-reviewed cryptographic constructions implemented via Go's standard library (`crypto/sha256`, `crypto/aes`, `crypto/cipher`, `crypto/ed25519`, `crypto/rand`, `crypto/subtle`) and `golang.org/x/crypto` (`blake2b`, `argon2`, `chacha20poly1305`). **No custom ciphers or protocols are used.**

## Cryptographic Primitive Summary

| Function | Algorithm(s) | Parameters / Key Size | Purpose |
| --- | --- | --- | --- |
| **Content Digest & Merkle Tree** | `sha256` (default) or `blake2b-256` | 256-bit output, algorithm-prefixed (`sha256:...` / `blake2b-256:...`) | Chunk addressing, integrity verification, Merkle root |
| **Digital Signature** | `Ed25519` | 256-bit seed / 64-byte detached signature | Canonical manifest authenticity |
| **Password-Based KDF** | `Argon2id` | Random salt per workspace (`kdf_salt_hex` in `config.json`), memory-hard derivation -> 256-bit KEK | Derives KEK from `URE_PASSPHRASE` |
| **AEAD Envelope Encryption** | `AES-256-GCM` or `XChaCha20-Poly1305` | 256-bit DEK per object, CSPRNG nonce, AAD binding | Authenticated confidentiality for CAS chunks |
| **Token Comparison** | `crypto/subtle.ConstantTimeCompare` | Fixed-time byte compare | Bearer auth verification in `ure serve` |
| **Audit Hash Chain** | `SHA-256` | 256-bit chaining (`seq`, `timestamp`, `event_type`, `actor`, `details_json`, `prev_hash`, joined with `\|`) | Tamper-evident append-only audit ledger |

## Separation of Domains

```mermaid
flowchart TB
    P["Plaintext FastCDC Chunk"] --> D["Plaintext Digest (sha256 / blake2b-256)"]
    P --> Z["Optional Zstd Compression"]
    Z --> E["Optional Envelope AEAD (unique 256-bit DEK)"]
    K["External KEK (Argon2id(URE_PASSPHRASE) or URE_MASTER_KEY_FILE)"] --> W["Wrap DEK (AEAD + AAD)"]
    E --> CAS[("objects/<algo>/<2hex>/<2hex>/<digest>")]
    W --> CAS
    D --> M["Canonical Manifest JSON"]
    M --> S["Optional Detached Ed25519 Signature (.sig)"]
```

### Why Hash != Authenticate != Encrypt

- Hashing alone (`sha256`) detects accidental corruption—an attacker who modifies both a chunk and the manifest recomputes valid hashes.
- Signing (`Ed25519`) prevents forgery—only holders of `ed25519.key` can seal trusted manifests, verified offline against `ed25519.pub`.
- Encryption (`AEAD`) prevents disclosure—even with full read access to `objects/`, attackers cannot recover chunk contents without the KEK.

## Nonce & Key Uniqueness Invariants

1. **Random Per-Object DEK**: Every new encrypted CAS object generates a fresh 32-byte DEK via `crypto/rand`.
2. **No Nonce Reuse**: Fresh CSPRNG nonces are drawn independently for DEK wrapping and payload sealing. With `XChaCha20-Poly1305`, the 192-bit nonce makes random collision probability negligible even across massive object stores.
3. **AAD Context Binding**: Object identifier/digest and object type are authenticated as Associated Data (AAD) so swapping ciphertext file A into path B fails authentication immediately with exit code `4` (`ERR_CRYPTO`).
4. **Canonical Signing Input**: Ed25519 signs the exact serialized manifest bytes (`manifests/<checkpoint_id>.json`); any whitespace, key-order, or field modification invalidates `.sig`.

## Algorithm Migration Notes

- Workspaces declare `hash_algo` and `cipher` explicitly in `config.json`.
- Hash objects are namespaced by `<algo>/` under `objects/`, preventing collision during future algorithm transitions (see [`ADR-004`](../13-design/architecture-decisions/ADR-004-cryptographic-hash-agility-sha256-blake2b.md)).

## Related Documents

- [Encryption Guide](encryption.md)
- [ADR-011 Envelope AEAD Encryption & Key Separation](../13-design/architecture-decisions/ADR-011-envelope-aead-encryption-and-key-separation.md)
