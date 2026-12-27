# Known Limitations & Honest Engineering Boundaries

Transparency about constraints is mandatory for mission-critical recovery software. Operators should evaluate every limitation below before deploying URE in production.

## 1. Filesystem Semantics

- **Atomic Per File, Not Per Tree**: Every restored file is copied next to its target and renamed there, so one file is never half written, whichever mount `<storage>` is on. A recovery of many files is a sequence of such renames: a reader can briefly see old and new files together. The journal makes the whole sequence recoverable (`ure doctor --heal`), not instantaneous.
- **Not Captured**: Empty directories, directory modes, Windows ACLs, extended attributes and hard links. Owner and group are kept on Unix as far as the process has the right to set them.
- **Unchanged-File Shortcut**: With `--parent`, a file with the same size and modification time counts as unchanged and is not read again. A tool that changes contents but restores the timestamp defeats this; create a checkpoint without `--parent` if that matters.
- **Open File Handles on Windows**: On Windows, processes holding open exclusive handles to a file or SQLite database can block replacement during swap, causing recovery to abort or require process quiescing prior to swap.

## 2. Database Adapter Scope (`v0.1.0`)

- **SQLite**: Supports safe online snapshot capture and `PRAGMA integrity_check` verification/rehearsal. Very large write-heavy SQLite databases still experience snapshot I/O load during copy.
- **PostgreSQL**: Snapshots hold rows and sequence values, **not** the schema (see [PostgreSQL Integration](../06-integrations/postgresql.md)). It is **not** a physical WAL PITR replacement for multi-terabyte OLTP clusters. Validate restores in staging with realistic data sizes.
- **External Replicas & Caches**: Restoring a primary database does not automatically reset downstream Redis caches, search indexes, or Kafka consumer offsets unless explicitly coordinated via Saga compensations or health checks.

## 3. Security & Privilege Boundaries

- **Root / Administrator Compromise**: Local WORM locks (`--worm-hours`), `workspace.lock`, and `0600` `<storage>/api.token` files cannot stop an attacker who controls OS `root`, `Administrator`, or `SYSTEM`. Mitigate by replicating encrypted CAS objects off-host to S3-compatible storage configured with **Object Lock (`COMPLIANCE` mode)** and keeping signing/encryption keys outside the host.
- **Metadata Leakage**: Envelope AEAD encrypts CAS chunk contents inside `<storage>/objects/`, **not** operational metadata inside `metadata.db` or manifest fields (labels, tags, resource IDs, relative paths, file sizes, timestamps, hashes). Never embed passwords, API tokens, or PII inside checkpoint labels or filenames.
- **Irrecoverable Key Loss**: Loss of the external KEK (`URE_PASSPHRASE` or `URE_MASTER_KEY_FILE`) makes encrypted chunks permanently unreadable. There is no recovery backdoor.
- **Non-Loopback HTTP Transport**: `ure serve` defaults to `127.0.0.1:8420`. Exposing it on `0.0.0.0` or a routed interface without `--tls-cert` and `--tls-key` (or an authenticating HTTPS reverse proxy) transmits Bearer tokens over plaintext HTTP.

## 4. Concurrency & Locking Model

- Mutating operations hold an exclusive operating-system lock on `<storage>/workspace.lock`. Concurrent writers fail immediately with exit code `7` (`ERR_LOCKED`) rather than risking interleaved metadata or CAS garbage-collection races.
- In `v0.1.0`, SQLite WAL metadata storage targets single-host or single-writer deployments; multi-host concurrent write fleets require PostgreSQL metadata backend evolution (see [`ROADMAP.md`](../../ROADMAP.md)).

## 5. Ransomware Entropy Tripwire False Positives & Negatives

- Legitimate high-entropy files (compiled binaries, `.zst`/`.gz`/`.zip` archives, encrypted databases, PNG/JPEG media, ML model weights) naturally approach Shannon entropy `~7.5–8.0` bits/byte. Configure `--max-entropy-delta` carefully per workload and exclude expected compressed build artifacts if necessary.
- Conversely, an attacker performing **slow, low-volume** corruption or modifying only structured JSON/SQL text may stay beneath a high entropy threshold; combine entropy monitoring with `--deny-glob`, `--immutable-glob`, Ed25519 manifest signing, and deletion-count caps (`--max-deleted`).

## 6. External Process Isolation During `ure agent guard`

`ure agent guard` wraps a child process, captures a baseline checkpoint before running it, evaluates the resulting workspace diff/entropy against policy, and can revert violations (`--auto-revert=true`). Because it is not a kernel sandbox, a malicious child process could still perform **external network exfiltration** or modify paths **outside registered resources** while executing. Always combine `ure agent guard` with OS containers, restricted user accounts, or network egress controls when running untrusted agents.

## 7. Compensation Best-Effort Limits

In distributed Sagas (`ure tx begin` / `tx compensate` / `tx abort`), a failing or non-idempotent remote HTTP endpoint or unavailable SQL server can leave a compensation incomplete. URE tracks compensation status explicitly in transaction history rather than claiming silent success.

## 8. Benchmark Transparency

Performance depends heavily on CPU SHA-256/BLAKE2b/AES-NI hardware acceleration, Zstd level, SSD/NVMe fsync latency, OS file-system semantics, and file compressibility. The numbers in the [README](../../README.md#reproducible-benchmarks) come from one run on one laptop. Measure on your exact target hardware using:

```bash
go test -bench=. -benchmem ./...
```

## Related Documents

- [Non-Goals](non-goals.md)
- [Threat Model](../08-security/threat-model.md)
- [Performance Tuning](../09-operations/performance-tuning.md)
- [Roadmap](../../ROADMAP.md)
