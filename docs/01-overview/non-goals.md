# Non-Goals

Defining what Universal Recovery Engine (URE) explicitly **does not** attempt to build keeps its attack surface small, its recovery semantics auditable, and its codebase maintainable.

## 1. Not a Bare-Metal Disk or VM Image Backup Appliance

URE captures explicitly registered application-level resources (`file`, `directory`, `sqlite`, `postgres`, `custom`). It does **not** perform sector-level block device imaging, kernel-level copy-on-write filesystem snapshotting (use ZFS, Btrfs, LVM, or cloud EBS snapshots for that), or full OS/hypervisor recovery.

## 2. Not a Git Replacement

While both Git and URE use content-addressed objects and DAG-style history, they serve distinct purposes:

| Concern | Git | URE |
| --- | --- | --- |
| Primary object | Source code history, branches, merges | Runtime application state, DBs, configs, agent workspaces |
| Large binary / DB files | Poor fit without LFS | FastCDC variable-length chunking + Zstd deduplication |
| Crash-safe live swap | No (checkout can leave dirty/conflicted tree) | Yes (WAIJ two-phase staged swap + health auto-rollback) |
| Encryption at rest | No built-in AEAD | Envelope AEAD (`aes-256-gcm` / `xchacha20-poly1305`) |
| WORM & entropy guards | No | Yes |
| Distributed Sagas | No | Yes |

Use Git for source collaboration; use URE for runtime state recovery, deployments, DB migrations, and AI agent sandboxes.

## 3. Not a Continuous Synchronous Database Replication Engine

URE creates consistent point-in-time snapshots (e.g., SQLite online backup / PostgreSQL logical dump). It is **not** a replacement for PostgreSQL physical streaming replication, WAL archiving (e.g., pgBackRest / Barman), Litestream continuous SQLite replication, or multi-region active-active clustering.

## 4. Not a SaaS Control Plane or Hosted Backup Vendor

URE deliberately rejects:
- Mandatory cloud accounts or license servers.
- Built-in telemetry or usage analytics sent to maintainers.
- Proprietary closed storage formats requiring vendor software to inspect.

Teams running managed infrastructure may wrap `ure` in their own orchestration, but the core project remains 100% self-hosted and air-gapped capable.

## 5. Not a Global Distributed ACID Coordinator

URE does **not** attempt two-phase commit (2PC) across arbitrary third-party HTTP APIs, message brokers, or external SaaS providers. External side effects cannot be rolled back atomically unless the remote service participates in a lock/commit protocol; URE models them honestly as **best-effort, reverse-order idempotent Saga compensations**.

## 6. Not an Anti-Virus, EDR, or OS Sandbox / Hypervisor

`ure agent guard` provides deterministic pre-/post-execution snapshotting, glob-based policy evaluation, deletion limits, and Shannon entropy delta checks. It does **not** replace OS-level isolation primitives (containers, seccomp, AppArmor, SELinux, gVisor, Firecracker, Windows Job Objects) for preventing untrusted code from issuing arbitrary syscalls or outbound network requests *while* running.

## 7. Not a Secret Manager or KMS

URE accepts external Key Encryption Keys (`URE_PASSPHRASE` / `URE_MASTER_KEY_FILE`) and protects chunks at rest, and it scrubs secrets from logs—but it is **not** a replacement for HashiCorp Vault, AWS KMS, GCP Cloud KMS, or Azure Key Vault for runtime application credential storage, leasing, and rotation.

## 8. Not an LLM-Based Decision Engine

URE never consults an LLM to decide whether a checkpoint is valid, whether a file deletion is safe, or whether a rollback should proceed. Probabilistic models cannot serve as security or crash-recovery enforcement boundaries.

## Related Documents

- [Introduction](introduction.md)
- [Limitations](limitations.md)
- [Threat Model](../08-security/threat-model.md)
