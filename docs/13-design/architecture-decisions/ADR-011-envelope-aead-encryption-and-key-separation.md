# ADR-011: Envelope AEAD Encryption and Key Separation

- **Status**: Accepted
- **Date**: 2026-12-27
- **Deciders**: URE Architecture Maintainers

## Context

Earlier specifications referenced generic "encryption at rest" without specifying authenticated modes, key derivation functions, nonce hygiene, associated-data binding, or clean separation between stored data and Key Encryption Keys (KEKs). Using unauthenticated modes (AES-CBC without HMAC), single static keys across millions of objects, or storing keys beside backups undermines confidentiality and enables ciphertext tampering or cut-and-paste swapping attacks.

## Decision

Standardize **Envelope AEAD Encryption** with strict external key separation for all CAS objects when `cipher != "none"`:

1. **Authenticated Ciphers**:
   - `aes-256-gcm` (hardware AES-NI / ARMv8 Crypto acceleration, NIST/FIPS alignment).
   - `xchacha20-poly1305` (192-bit extended random nonce, fast cross-platform pure software performance).
2. **External KEK Sources** (never stored inside `<storage>/objects/`):
   - `URE_PASSPHRASE` processed via memory-hard **Argon2id** KDF with per-envelope random salt to derive a 256-bit KEK.
   - `URE_MASTER_KEY_FILE` referencing an external `0600` key file outside CAS object storage.
3. **Unique Per-Object 256-bit DEKs**: Each newly stored encrypted chunk generates a fresh CSPRNG 32-byte Data Encryption Key (DEK). The payload is sealed under the DEK; the DEK is wrapped under the KEK inside the object header.
4. **AAD Context Binding**: Object identifier/digest and object type are authenticated as Associated Data (AAD) on both DEK wrapping and payload sealing, defeating ciphertext swapping attacks.
5. **Fail-Closed Verification**: Wrong key, truncated ciphertext, or AAD mismatch returns exit code `4` (`ERR_CRYPTO`).
6. **Honest Metadata Scope**: Explicitly document that `metadata.db` and `manifests/*.json` remain unencrypted operational metadata so indexing/audit stay fast and transparent; operators must keep secrets out of labels, tags, and filenames.

## Alternatives Considered

- **Direct passphrase -> AES-CTR/CBC**: Rejected—no authentication tag (vulnerable to padding/bit-flip attacks), slow re-keying, poor key-wear isolation.
- **Single workspace DEK encrypting all chunks**: Rejected—makes key rotation require rewriting 100% of multi-terabyte CAS blobs and compresses nonce-collision margins at scale.
- **Custom escrow/recovery backdoor**: Rejected—violates zero-knowledge security integrity.

## Consequences

### Positive
- Strong confidentiality and tamper resistance even if an entire CAS disk or S3 bucket leaks.
- Future KEK rotation (`ure key rotate`, on roadmap) only re-wraps object headers without re-encrypting or re-uploading chunk bodies.
- Clean readiness for future external KMS/HSM KEK providers (AWS KMS, Vault Transit, PKCS#11).

### Negative
- Irrecoverable data loss if the external KEK is permanently lost.
- Modest envelope header byte overhead per stored CAS object.
- Argon2id derivation adds intentional CPU/memory work per cold key unlock.
