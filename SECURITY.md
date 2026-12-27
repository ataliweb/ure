# Security Policy

Universal Recovery Engine (URE) manages mission-critical state capture, cryptographic integrity verification, recovery execution, and autonomous AI agent containment. We treat security vulnerabilities, cryptographic defects, and recovery-safety regressions with the highest priority.

## Supported Versions

| Version | Supported | Notes |
| --- | --- | --- |
| `0.1.x` | Yes | Initial public release implementing the URE v1 wire, CLI, REST, MCP, and storage protocol |
| `< 0.1.0` | No | Pre-release development snapshots; not supported for production use |

## Reporting a Vulnerability

**Do not report security vulnerabilities via public GitHub issues, pull requests, or discussion threads.**

Please report suspected vulnerabilities through one of the following private channels:

1. **GitHub Private Vulnerability Reporting** (preferred): Use the repository's **Security -> Advisories -> Report a vulnerability** workflow.
2. **Encrypted / Private Email**: `security@universal-recovery-engine.org` (include `[URE-SECURITY]` in the subject line).

### What to Include in a Report

- Affected component (`cmd/ure`, `internal/crypto`, `internal/recovery`, `internal/mcp`, `sdks/python`, `sdks/typescript`, `sdks/php`, `pkg/uresdk`, or documentation).
- Exact `ure version` output, OS/architecture, storage configuration (`hash`, `cipher`, `compression`), and deployment topology (loopback CLI vs `ure serve` vs `ure mcp serve`).
- Minimal reproduction steps or proof-of-concept test case (avoid including real production secrets or live customer data).
- Estimated impact (e.g., path traversal, symlink escape, WORM bypass, AEAD nonce reuse, audit-chain forgery, remote auth bypass, or torn recovery).

### Response Targets

| Stage | Target SLA |
| --- | --- |
| Initial acknowledgement | Within 48 hours |
| Triage and severity assessment (CVSS v3.1) | Within 5 business days |
| Remediation plan / workaround guidance | Within 10 business days |
| Critical patch release | As soon as verified with regression tests |

We follow coordinated vulnerability disclosure and will credit reporters in release notes and advisories unless anonymity is requested.

## Security Architecture & Threat Model Summary

URE enforces defense-in-depth across four separated security domains:

| Control Domain | Mechanism | Protocol Enforcement |
| --- | --- | --- |
| **Integrity & Addressing** | `sha256` (default) or `blake2b-256` over Gear-hash FastCDC chunks and canonical Merkle manifests | Pre-restore verification fails closed with exit code `4` (`ERR_INTEGRITY`) |
| **Authenticity** | Detached Ed25519 manifest signatures (`ure keygen`, `--sign-key`, `--pub-key`, `require_signed`) | An invalid signature fails with exit code `4` (`ERR_SIGNATURE`); an unsigned checkpoint under `require_signed` is refused with `5` (`ERR_POLICY`) |
| **Confidentiality** | Envelope AEAD (`aes-256-gcm` or `xchacha20-poly1305`) with Argon2id-derived or external KEK wrapping per-object 256-bit DEKs | Associated Data (AAD) binds object ID and object type; wrong key or ciphertext tampering fails with exit code `4` (`ERR_CRYPTO`) |
| **Audit Non-Tampering** | Append-only hash-chained audit ledger (`ure audit verify`) | Detects insertion, modification, deletion, or reordering of entries |

For the complete adversary model and DFDs, see [`docs/08-security/threat-model.md`](docs/08-security/threat-model.md) and [`docs/08-security/cryptographic-design.md`](docs/08-security/cryptographic-design.md).

## Cryptographic & Ransomware Resilience Boundaries

### What URE Protects Against

- **Bit-rot and Silent Storage Corruption**: Every chunk read during verification, rehearsal, and restoration is hash-checked before staging or swapping.
- **Unauthorized Manifest Forgery**: Enabling `require_signed` forces Ed25519 verification against the configured trusted public key.
- **Storage Medium Exposure**: With `cipher` set to `aes-256-gcm` or `xchacha20-poly1305`, chunks at rest in `.ure/objects/` and S3-compatible buckets are encrypted under per-object random DEKs while the KEK remains external (`URE_PASSPHRASE` / `URE_MASTER_KEY` / `URE_MASTER_KEY_FILE`).
- **Path Traversal & Symlink Escape**: Canonical path validation rejects `..` segments, absolute path escapes, and symlinks pointing outside registered resource roots.
- **Arbitrary Code Execution via Restore**: URE never executes restored files and never invokes shell commands embedded inside checkpoint manifests. Health check commands come strictly from local operator configuration/CLI flags.
- **Ransomware & Rogue Agent Churn**: Local WORM retention locks (`--worm-hours`), policy `immutable_globs`, Shannon entropy-spike (`ΔH`) detection in `ure agent guard` and policy tripwires, and S3 Object Lock replication headers impede mass encryption and premature pruning.
- **Network Exposure**: `ure serve` binds strictly to `127.0.0.1:8420` by default and requires constant-time Bearer token verification (`Authorization: Bearer <token>`) on every endpoint except `GET /v1/healthz`. Auto-generated `<storage>/api.token` files use `0600` permissions.

### Known Security Limitations (Honest Boundaries)

1. **Same-Host Root / Administrator Compromise**: Local WORM locks and `0600` token files are enforced by the `ure` process and OS DAC permissions. An adversary holding OS `root` / `SYSTEM` privileges can bypass local locks, delete `<storage>` directly, or dump `URE_PASSPHRASE` from process memory. For resilience against full host compromise, replicate encrypted CAS objects to an S3-compatible bucket with **Object Lock in COMPLIANCE mode** and store KEKs/signing keys off-host.
2. **Metadata Database Privacy**: While CAS object chunks are encrypted under Envelope AEAD, `metadata.db` (SQLite WAL) and manifest JSON structures expose operational metadata (checkpoint labels, resource IDs, timestamps, relative paths, sizes, hashes). Avoid placing secrets in checkpoint labels, tags, or filenames.
3. **Zero-Knowledge Recovery Guarantee**: Losing the KEK (`URE_PASSPHRASE` together with `kdf_salt_hex` in `config.json`, or the master key) renders AEAD-encrypted chunks permanently unrecoverable. There is no backdoor or key-escrow service.
4. **TLS Requirement on Non-Loopback Binds**: Binding `ure serve` to a non-loopback address without `--tls-cert` and `--tls-key` (or a terminating mTLS/HTTPS reverse proxy) exposes Bearer tokens in cleartext.
5. **External Side Effects**: Compensating transactions in distributed Sagas are only as strong and idempotent as the registered HTTP/SQL compensation handlers.

## Secret Handling in Documentation, Issues, and Logs

URE automatically scrubs known secret patterns (API tokens, Bearer headers, DSN passwords, passphrases) from structured logs and audit exports. However, operators must still ensure:

- `URE_PASSPHRASE`, `URE_MASTER_KEY`, `URE_API_TOKEN`, and `ed25519.key` are never committed to Git.
- `<storage>/keys/ed25519.key` and `<storage>/api.token` are excluded from world-readable backups.
- `--json` outputs from `ure status` or `ure policy show` are reviewed before posting publicly.
