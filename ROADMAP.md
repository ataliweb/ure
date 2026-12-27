# Universal Recovery Engine (URE) Roadmap

This roadmap tracks implementation status honestly across Phases 1–8 using the standard status taxonomy:

- `COMPLETE` — Implemented, integrated, and covered by passing automated tests.
- `PARTIAL` — Core implementation present; specific secondary features or adapters remain incomplete.
- `EXPERIMENTAL` — Functional prototype available for testing; interfaces or guarantees may evolve.
- `PLANNED` — Specified in the architecture/ADRs and scheduled for a future milestone.

## Phase Status Overview (v0.1.0 Baseline)

| Phase | Scope | Target | Status |
| --- | --- | --- | --- |
| **Phase 1** | Core Zero-CGO Engine, CLI (`ure`), Config, Workspace Locking, Resource Registry | `v0.1.0` | `COMPLETE` (v0.1.0 core milestone) |
| **Phase 2** | FastCDC Merkle-DAG Checkpoint Engine, Zstd Compression, CAS Sharded FS, SQLite WAL Metadata | `v0.1.0` | `COMPLETE` (v0.1.0 core milestone) |
| **Phase 3** | Cryptographic Integrity (`sha256` / `blake2b-256`), Ed25519 Signatures, Envelope AEAD (`aes-256-gcm`, `xchacha20-poly1305`), Hash-Chained Audit Ledger | `v0.1.0` | `COMPLETE` (v0.1.0 core milestone) |
| **Phase 4** | 12-State WAIJ Two-Phase Recovery Orchestrator, Health Probes, Auto-Rollback, Isolated Rehearsal, `ure doctor --heal` | `v0.1.0` | `COMPLETE` (v0.1.0 core milestone) |
| **Phase 5** | Policy-as-Code, WORM Retention Locks, Shannon Entropy-Spike Tripwires, AI Agent Guard (`ure agent guard`), MCP Server (`ure mcp serve`) | `v0.1.0` | `COMPLETE` (v0.1.0 core milestone) |
| **Phase 6** | HTTP REST v1 Daemon (`ure serve`), Prometheus Metrics, Polyglot SDKs (Go, Python, TypeScript/Node.js, PHP) | `v0.1.0` | `COMPLETE` (v0.1.0 core milestone) |
| **Phase 7** | Database & Remote Storage Depth (PostgreSQL logical snapshots, S3 Object Lock replication, multi-node metadata fleets) | `v0.2.x` | `PARTIAL` (adapters defined; live cluster hardening ongoing) |
| **Phase 8** | Enterprise Security, External KMS Integration, Independent Wire-Compatible Engines (Rust), Multi-Region Rehearsal Federation | `v0.3.x–v1.0.0` | `PLANNED` |

> **Note on Honest Verification**: Individual release notes and CI status badges are the authoritative source for exact build/test verification on each commit. Any backend requiring external infrastructure (live PostgreSQL cluster, live AWS S3 Object Lock bucket, or hardware KMS) should be validated in your target environment prior to production rollout.

## Short-Term Roadmap (`v0.1.x` – `v0.2.0`)

- **Hardened PostgreSQL Adapter**: Expanded live integration matrix covering PostgreSQL 14–17 logical dump/restore, schema fingerprint verification, and ephemeral rehearsal databases (`docs/06-integrations/postgresql.md`).
- **S3-Compatible Object Storage & Object Lock Replication**: Automated replication worker pushing locally sealed CAS chunks and manifests to AWS S3, MinIO, Cloudflare R2, or Ceph RGW with `COMPLIANCE`/`GOVERNANCE` retention headers (`docs/06-integrations/s3-compatible-storage.md`).
- **Expanded Chaos & Fault-Injection Harness**: Deterministic power-loss simulation matrix covering every WAIJ transition barrier across Windows NTFS, Linux ext4/xfs, and macOS APFS.
- **Reproducible Benchmark Suite**: Automated CI benchmark jobs publishing verified throughput (MB/s), FastCDC deduplication ratios, checkpoint latency, and RTO figures with full host CPU/OS/SSD metadata.
- **OpenTelemetry Tracing Export**: Optional OTLP trace spans correlating CLI/SDK/HTTP/MCP requests across staging, swap, health-probe, and compensation steps.

## Mid-Term Roadmap (`v0.3.0` – `v0.5.0`)

- **External KMS & HSM Key Wrapping**: Native KEK providers for AWS KMS, GCP Cloud KMS, Azure Key Vault, HashiCorp Vault Transit, and PKCS#11 hardware tokens—removing reliance on static passphrase environment variables (`ADR-011`).
- **Envelope Key Rotation Utility**: `ure key rotate` command re-wrapping per-object DEKs in-place without re-uploading or re-encrypting multi-terabyte CAS chunk bodies.
- **Container & Volume Snapshot Adapters**: First-class Docker volume pause/snapshot/restore integration (`docs/06-integrations/docker.md`) and Kubernetes CSI sidecar helpers.
- **Delta Sync & Peer-to-Peer CAS Mirroring**: Efficient set-reconciliation protocol transferring only missing Merkle chunks between air-gapped sites.
- **Richer Policy Language**: Declarative per-resource and per-principal RBAC rules, scheduled maintenance windows, and multi-party approval quorum tokens (`M-of-N` Ed25519 approval signatures).
- **Enhanced MCP Tooling**: Resource inspection prompts, structured diff summaries, and policy dry-run tools aligned with evolving Model Context Protocol specifications.

## Long-Term Roadmap (`v1.0.0+`)

- **URE Wire & Storage Protocol v1.0 Freeze**: Formal stability guarantee with cross-version manifest backward compatibility and conformance test suite.
- **Secondary Engine Implementation (Rust)**: Clean-room Rust implementation passing the exact v1 wire, storage, and cryptographic conformance suite (`ADR-001`, `ADR-002`).
- **Continuous Rehearsal Scheduler**: Automated background daemon executing scheduled isolated rehearsals against off-host replicas and publishing signed RTO/RPO compliance reports.
- **Formal Verification of WAIJ State Machine**: TLA+ model checking of the 12-state Write-Ahead Intent Journal recovery protocol under concurrent crash, retry, and double-fault schedules.
- **Additional Polyglot SDKs**: Community-maintained Java, C#/.NET, and Ruby SDKs sharing the identical dual-transport (`CLI IPC` + `HTTP REST v1`) contract and `0..7` error taxonomy.

## How to Influence the Roadmap

1. Open a feature request using `.github/ISSUE_TEMPLATE/feature_request.yml` describing the recovery failure mode and operational constraints.
2. For protocol-level or cryptographic proposals, draft an Architecture Decision Record (`ADR-013+`) following [`CONTRIBUTING.md`](CONTRIBUTING.md).
3. See [`docs/01-overview/non-goals.md`](docs/01-overview/non-goals.md) for capabilities intentionally outside URE's scope.
