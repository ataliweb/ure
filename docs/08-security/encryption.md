# Encryption at Rest

URE implements **Envelope AEAD Encryption** to protect immutable CAS chunks inside `<storage>/objects/` while keeping Key Encryption Keys (KEKs) strictly outside the storage directory.

## Initializing an Encrypted Workspace

Choose between `aes-256-gcm` (hardware AES-NI / ARMv8 Crypto acceleration) and `xchacha20-poly1305` (192-bit extended nonce, fast pure software performance):

```bash
export URE_PASSPHRASE="use-a-high-entropy-secret-passphrase"
ure init \
  --storage ./.ure \
  --hash sha256 \
  --cipher aes-256-gcm \
  --compression zstd
```

Or using `xchacha20-poly1305` with `blake2b-256`:

```bash
export URE_PASSPHRASE="use-a-high-entropy-secret-passphrase"
ure init \
  --storage ./.ure \
  --hash blake2b-256 \
  --cipher xchacha20-poly1305 \
  --compression zstd
```

## Key Material Supply Options

| Variable | Description | Operational Guidance |
| --- | --- | --- |
| `URE_PASSPHRASE` | High-entropy passphrase fed into memory-hard **Argon2id** KDF to derive the 256-bit KEK | Inject from CI secret store or interactive prompt; never hardcode in scripts/Git |
| `URE_MASTER_KEY` | The 256-bit KEK itself as 64 hex characters; wins over the file | Inject from a secret manager |
| `URE_MASTER_KEY_FILE` | File holding the KEK as 64 hex characters (`openssl rand -hex 32 > key`, `0600` permissions) | Store on a separate restricted path or tmpfs mount outside `<storage>` |

> **Critical Zero-Recovery Warning**: There is **no backdoor, key-escrow, or master reset** for encrypted workspaces. If you lose the passphrase or master key file, all encrypted chunks are permanently unrecoverable. Store offline disaster-recovery copies of the KEK securely (e.g., sealed physical safe / hardware vault / enterprise KMS).

> Setting one of these variables makes `ure init` choose `aes-256-gcm` unless you pass `--cipher`. With `--cipher none`, a key in the environment has no effect and `ure` warns about it.

> `config.json` holds the Argon2id salt (`kdf_salt_hex`). Each encrypted object also carries the salt it was sealed with, but back up `config.json` anyway: the workspace does not open without it. Its `key_check` field makes URE refuse a wrong key at once.

## What IS and IS NOT Encrypted

| Artifact | Encrypted by Envelope AEAD? | Mitigation for Unencrypted Items |
| --- | --- | --- |
| CAS chunk payloads (`objects/...`) | **Yes** (if `--cipher != none`) | Per-object random 256-bit DEK + AAD |
| `metadata.db` (labels, tags, resource IDs, timestamps, paths) | **No** | Do not put secrets/PII in labels, tags, or filenames; apply OS ACLs (`0700` dir / `0600` files) |
| `manifests/<checkpoint_id>.json` (relative paths, sizes, hashes) | **No** | Keep manifests inside restricted `<storage>` / private encrypted S3 bucket |
| `keys/ed25519.key` | Private key file (`0600`) | Restrict ACLs; keep offline backup separately |
| `api.token` | Plaintext secret file (`0600`) | Prefer injecting `URE_API_TOKEN` from secret manager |

## Choosing Between `aes-256-gcm` and `xchacha20-poly1305`

- Pick **`aes-256-gcm`** if your compliance posture favors NIST/FIPS-aligned primitives and your servers expose AES-NI / ARMv8 AES instructions.
- Pick **`xchacha20-poly1305`** for broad cross-platform software speed (including older VMs or ARM boards lacking AES acceleration) and 192-bit random nonce safety margins.

## Testing Decryption Continuously

Always run `ure checkpoint verify` and `ure recovery rehearsal` under the intended runtime key source to prove you actually possess the matching KEK—never wait until a production outage to validate key retrieval.

## Failure Behavior

Wrong passphrase, corrupted ciphertext, truncated object, or swapped object file (AAD mismatch) always fails closed with exit code **`4`** (`ERR_CRYPTO` / `ERR_INTEGRITY`).
