# Security Best Practices Checklist

Use this actionable checklist to harden Universal Recovery Engine (URE) across developer workstations, CI/CD runners, and production servers.

## Storage & Cryptographic Hygiene

- [ ] Initialize production workspaces with Envelope AEAD encryption (`--cipher aes-256-gcm` or `--cipher xchacha20-poly1305`).
- [ ] Supply `URE_PASSPHRASE` or `URE_MASTER_KEY_FILE` exclusively from a secret manager, KMS wrapper, or protected tmpfs file—never commit keys to Git.
- [ ] Keep offline emergency escrow copies of the KEK; verify decryption periodically via `ure recovery rehearsal`.
- [ ] Generate Ed25519 keys with `ure keygen`; store `ed25519.key` strictly off-host or under `0600` release-runner permissions, and enforce `ure policy set --require-signed=true` on runtime hosts.
- [ ] Restrict `<storage>` directory permissions (`0700` on Linux/macOS; restricted NTFS ACLs via `icacls` on Windows).
- [ ] Never embed passwords, tokens, DSNs, or PII in checkpoint `--label`, `--tag`, or filenames (metadata is unencrypted).

## Policy & Ransomware Controls

- [ ] Enable `--require-approval=true` in production (`ure policy set --require-approval=true`).
- [ ] Cap automated rollback loops with `--max-recoveries-per-hour 3` (or workload-appropriate value).
- [ ] Protect critical configuration paths with `--immutable-glob` (e.g., `secrets/**`, `*.pem`).
- [ ] Lock nightly/release checkpoints using `--worm-hours 168` (or higher per compliance policy).
- [ ] Replicate encrypted `objects/` and signed `manifests/` off-host to an S3-compatible bucket with **Object Lock (`COMPLIANCE` mode)**.
- [ ] Verify audit chain integrity regularly (`ure audit verify`) and archive `ure audit export` head hashes off-host.

## Network & Service Hardening (`ure serve`)

- [ ] Keep `--addr` bound to `127.0.0.1:8420` unless remote access is strictly required.
- [ ] Always enable `--tls-cert` and `--tls-key` (or terminate mTLS/HTTPS in front of loopback) when exposing outside `127.0.0.1`.
- [ ] Inject a 256-bit random `URE_API_TOKEN` from a secret manager and rotate it periodically.
- [ ] Run `ure serve` under a dedicated unprivileged OS user (`ure`), never `root` or `SYSTEM`.
- [ ] Do not expose `GET /v1/metrics` to the public Internet (even authenticated, keep Prometheus scraping on internal networks).

## AI Agent & CI/CD Hardening

- [ ] Wrap autonomous coding agents with `ure agent guard --deny-glob ".env*" --max-deleted 5 --max-entropy-delta 1.5 --auto-revert=true -- ...`.
- [ ] Combine `ure agent guard` with OS containers / restricted user accounts (URE is not a kernel network sandbox).
- [ ] Validate release binary SHA-256 checksums before deploying `ure` into CI runners or production hosts.
- [ ] Run `ure checkpoint verify` and `ure recovery rehearsal` as blocking gates before high-risk migrations.

## Related Documents

- [Threat Model](threat-model.md)
- [Cryptographic Design](cryptographic-design.md)
- [SECURITY.md](../../SECURITY.md)
