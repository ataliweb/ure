# Threat Model

This threat model analyzes assets, adversaries, trust boundaries, attack vectors, concrete mitigations, and residual risks for **Universal Recovery Engine (URE) v0.1.0**.

## Protected Assets

1. **Live registered resources** (`file`, `directory`, `sqlite`, `postgres`, `custom`).
2. **Sealed checkpoint manifests** (`<storage>/manifests/*.json` + `.sig`).
3. **Immutable CAS chunks** (`<storage>/objects/...`).
4. **Cryptographic secrets**: external KEK (`URE_PASSPHRASE` / `URE_MASTER_KEY_FILE`), Ed25519 private signing key (`keys/ed25519.key`), HTTP Bearer token (`api.token` / `URE_API_TOKEN`), database DSNs.
5. **WAIJ crash-recovery journals** (`<storage>/journal/*.json`) and pinned safety checkpoints.
6. **Hash-chained audit ledger** (`audit_log` in `metadata.db`).

## Adversary Profiles

| Adversary | Capabilities | Primary Risk |
| --- | --- | --- |
| **A1: Accidental Operator / Buggy Deploy** | Valid CLI/SDK access, unintentional bad migrations or `rm` | Data loss, torn upgrades, broken schemas |
| **A2: Rogue / Hallucinating AI Agent** | High-speed repo/command edits, optional MCP client access | Mass deletions, `.env` overwrites, out-of-scope edits |
| **A3: Unprivileged Malware / Ransomware** | Encrypts user-writable files, attempts naive backup pruning | Silent backup destruction, mass high-entropy overwrite |
| **A4: Storage / Bucket Attacker** | Read/write access to disk backups or leaked S3 bucket | Plaintext exfiltration, bit-flip tampering, manifest forgery |
| **A5: Network Attacker** | Access to LAN/host loopback or exposed `ure serve` port | Unauthorized remote rollback, token sniffing |
| **A6: Host `root` / `SYSTEM` Compromise** | Full OS kernel/admin privilege | Bypasses local DAC, reads process memory, deletes `<storage>` |

## Threat-to-Control Matrix

| Threat Vector | Relevant Adversaries | URE Countermeasure | Residual Risk / Honest Limit |
| --- | --- | --- | --- |
| **T1: Torn recovery on crash (`SIGKILL`/power loss)** | A1 | 12-state WAIJ journal, `.ure/staging/<op_id>/`, pinned safety baseline, `ure doctor --heal` | Cross-device swap relies on replay window; Windows open handles can stall swap |
| **T2: Bit-rot or tampered CAS chunk** | A4 | Pre-restore digest verification (`sha256` / `blake2b-256`) failing closed with exit `4` | Requires off-host replica to actually recover uncorrupted bytes |
| **T3: Forged / substituted manifest** | A4 | Detached Ed25519 signatures (`.sig`) + `--require-signed=true` policy | Requires protecting `ed25519.key` separately from restore host |
| **T4: Stolen backup medium / cloud leak** | A4 | Envelope AEAD (`aes-256-gcm` / `xchacha20-poly1305`) + AAD binding + external KEK | Metadata (`metadata.db`, paths, labels, sizes) remains unencrypted |
| **T5: Path traversal (`../`) & symlink escape** | A2, A4 | Canonical root prefix confinement; symlink escape rejection | None for confined adapters; verify custom adapters follow rules |
| **T6: Arbitrary code execution via restore** | A4 | Restored files never executed; health check probes never read from manifests | Operator-configured HTTP/TCP endpoints must themselves be trusted |
| **T7: Mass deletion / encryption by ransomware or AI agent** | A2, A3 | WORM locks (`--worm-hours`), `immutable_globs`, `--deny-glob`, `--max-deleted`, Shannon entropy tripwire (`ΔH`) | High-entropy legitimate builds cause false positives; slow low-entropy corruption evades `ΔH` |
| **T8: Unauthorized HTTP API rollback** | A5 | `127.0.0.1` default bind, constant-time Bearer token check, `--require-approval`, rate limits, TLS option | Binding `0.0.0.0` without TLS exposes Bearer token in cleartext |
| **T9: Audit ledger editing / erasure** | A3, A4 | Append-only SHA-256 hash chain (`ure audit verify`) | Attacker with full disk write can rewrite entire chain unless head hash is exported off-host |
| **T10: Secret leakage in logs / crash dumps** | A1–A5 | Automated scrubbing of tokens, Bearer headers, DSN passwords, passphrases | Avoid placing secrets in checkpoint labels, tags, or filenames |
| **T11: Local `root` / `SYSTEM` deletes `.ure/`** | A6 | **Mitigated only by off-host architecture**: S3 Object Lock (`COMPLIANCE`) + external KEK/signing keys | Local WORM lock cannot stop OS `root` / `SYSTEM` |

## Reporting Threats

See [`SECURITY.md`](../../SECURITY.md) for private vulnerability disclosure instructions.
