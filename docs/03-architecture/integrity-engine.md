# Integrity & Cryptography Engine

URE strictly separates four cryptographic responsibilities so that a failure or omission in one layer never creates a false sense of security in another.

## The Four Independent Layers

| Layer | Purpose | Primitive(s) | Storage Artifact |
| --- | --- | --- | --- |
| **Content Integrity** | Detect bit-rot, truncation, tampering | `sha256` (default) or `blake2b-256` | Chunk digests & Merkle root inside `manifests/<id>.json` |
| **Authenticity** | Prove manifest origin & seal | Detached **Ed25519** signatures | `manifests/<id>.sig` + `keys/ed25519.pub` |
| **Confidentiality** | Protect CAS payloads at rest | **Envelope AEAD** (`aes-256-gcm` or `xchacha20-poly1305`) | Header + wrapped 256-bit DEK + ciphertext inside `objects/...` |
| **Audit Non-Tampering** | Detect log editing, deletion, reordering | Append-only SHA-256 hash chain | `audit` rows in `metadata.db` |

## Cryptographic Hash Agility

Every digest stored by URE is self-describing with an algorithm prefix:

```text
sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
blake2b-256:0e5751c026e543b2e8ab2eb06099daa1d1e5df47778f7787faab45cdf12fe3a8
```

- Selected at workspace initialization (`ure init --hash sha256|blake2b-256`).
- `sha256` is the default for broad FIPS/compliance ecosystem compatibility and hardware SHA-NI acceleration.
- `blake2b-256` provides high software throughput on CPUs lacking SHA-NI extensions while retaining 256-bit collision/preimage margins comparable to SHA-2.
- All comparisons execute in fixed digest length; algorithm mismatches fail closed with exit code `4`.

## Detached Ed25519 Manifest Signing

```bash
# 1. Generate keypair
ure keygen --out-dir ./.ure/keys

# 2. Sign at checkpoint creation
ure checkpoint create --label "release-2.0" --sign-key ./.ure/keys/ed25519.key

# 3. Verify against trusted public key
ure checkpoint verify <id> --pub-key ./.ure/keys/ed25519.pub

# 4. Enforce signatures globally for recovery
ure policy set --require-signed=true
```

Ed25519 signs the **exact canonical JSON bytes** of `<storage>/manifests/<checkpoint_id>.json`. Because the manifest embeds the Merkle root covering every file path, mode, and FastCDC chunk digest, verifying one 64-byte signature transitively authenticates the entire snapshot tree.

## Envelope AEAD Encryption

When initialized with `--cipher aes-256-gcm` or `--cipher xchacha20-poly1305`:

```mermaid
flowchart TB
    EXT["External KEK Source (URE_PASSPHRASE + Argon2id OR URE_MASTER_KEY / URE_MASTER_KEY_FILE)"]
    DEK["Fresh Random 256-bit Per-Object DEK"]
    WRAP["AEAD Wrap(KEK, nonce_w, DEK, AAD=object_id||type)"]
    BODY["AEAD Seal(DEK, nonce_b, compressed_chunk, AAD=object_id||type)"]
    BLOB["Stored CAS Object: [Header | Salt/Params | Wrapped DEK | Ciphertext + Auth Tag]"]

    EXT --> WRAP
    DEK --> WRAP
    DEK --> BODY
    WRAP --> BLOB
    BODY --> BLOB
```

Design properties:
- **Per-object random 256-bit DEKs** bound cryptographic wear limits even across millions of chunks.
- **Unique CSPRNG nonces** generated per encryption operation (never counter-reused across crashes).
- **Key check**: `config.json` holds a small sealed value (`key_check`). A wrong passphrase or key is refused when the workspace is opened, before anything is written with it.
- **Associated Data (AAD)** binds the ciphertext to its object digest/identifier and object type, preventing **cut-and-paste object swapping attacks** (replacing chunk A's ciphertext file with chunk B's valid ciphertext).
- **Zero-downtime rotation ready**: Re-wrapping DEKs changes only the object envelope header, not the underlying ciphertext (planned CLI helper in `ROADMAP.md`).
- **XChaCha20-Poly1305** uses 192-bit extended nonces—ideal for random nonce generation at scale and software performance on CPUs without AES-NI.
- **AES-256-GCM** leverages AES-NI / ARMv8 Crypto extensions for maximum throughput where hardware acceleration exists.

## Hash-Chained Tamper-Evident Audit Ledger

Each row committed to `audit` commits the previous row's hash:

```text
entry_hash = SHA256("seq|timestamp|event_type|actor|details_json|prev_hash")   # fields joined with "|"
```

- Sequence `1` chains from a fixed genesis hash (64 ASCII zero hex characters).
- `details_json` includes the correlation ID.
- Deleting a row in the middle breaks `seq` continuity and `prev_hash` linkage.
- Modifying any field invalidates `entry_hash` and cascades across every subsequent row.
- `ure audit verify` recomputes the entire chain and fails non-zero upon any anomaly.
- **Cutting off the newest rows leaves a valid, shorter chain.** To detect that, keep the head hash elsewhere and run `ure audit verify --expect-head <hash>`: it fails if the ledger no longer contains that entry.
- `ure audit export --out audit.jsonl` exports newline-delimited JSON records for external SIEM archival (a head hash stored off-host exposes a rewritten chain).

See also: [Cryptographic Design](../08-security/cryptographic-design.md), [Encryption](../08-security/encryption.md), and [ADR-011](../13-design/architecture-decisions/ADR-011-envelope-aead-encryption-and-key-separation.md).
