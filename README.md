# Universal Recovery Engine (URE)

**English** | [Türkçe](README.tr.md)

[![License: Apache-2.0](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)
[![Core: Zero-CGO Go](https://img.shields.io/badge/Core-Go_Zero--CGO-00ADD8.svg)](go.mod)
[![Protocol: URE v1](https://img.shields.io/badge/Protocol-URE_v1-success.svg)](docs/13-design/protocol-specification.md)
[![AI Safety: MCP Ready](https://img.shields.io/badge/MCP-JSON--RPC_2.0-8A2BE2.svg)](docs/06-integrations/ai-agents.md)
[![SDKs: Python | TypeScript | PHP | Go](https://img.shields.io/badge/SDKs-Python_%7C_TypeScript_%7C_PHP_%7C_Go-orange.svg)](docs/04-sdk/sdk-overview.md)

> **Self-hosted, language-independent deterministic state capture, Merkle-CDC deduplicated checkpointing, crash-only two-phase atomic recovery, distributed sagas, and AI agent workspace guardrails.**

Universal Recovery Engine (**URE**) is an open-source recovery infrastructure designed to be embedded directly into backend applications, database migration pipelines, CI/CD deployments, and autonomous AI agent sandboxes. Unlike traditional backup tools that merely copy bytes and hope restoration works, URE treats **recoverability as an enforceable, cryptographically verifiable, health-validated state machine**.

URE is **100% self-hosted**—no SaaS accounts, no mandatory cloud control plane, no telemetry, and zero external LLM dependencies.

---

## Why URE? (The Gap Between Backups and True Recovery)

| Operational Failure Mode | Naive Script / Backup Tool | Universal Recovery Engine (URE) |
|---|---|---|
| **Process crash or power loss mid-restore** | Leaves production directory torn (half-old, half-new) and corrupts fallback backups on retry | **12-State Write-Ahead Intent Journal (WAIJ)** stages & verifies artifacts in isolation, pins a pre-recovery safety checkpoint, and reconciles torn journals via `ure doctor --heal` |
| **Files restored, but app/DB fails to boot** | Reports exit code `0` ("files copied") while production is down | Executes post-recovery **Health Evaluators** (`HTTP`, `TCP`, `SQLite PRAGMA integrity_check`, `file_hash`) and **automatically rolls back** (exit code `6`) on probe failure |
| **Frequent snapshots of large files / DBs** | Duplicates multi-gigabyte files on 1-byte edits | **Gear-Hash FastCDC** variable-length chunking (`16–256 KiB`, avg `64 KiB`) + **Merkle-DAG CAS** + **Zstandard** compression (**98.8% chunk reuse** on shifted 4 MiB buffers) |
| **Ransomware or rogue AI agent mass-mutation** | Overwrites or deletes local backup folders silently | **WORM Retention Locks**, **Shannon Entropy-Spike (`ΔH`) Tripwires** that freeze GC pruning, path deny-globs, and S3 Object Lock headers |
| **Irreversible external API / SQL side effects** | Cannot roll back external webhooks or third-party calls | **Distributed Saga Coordinator** executing idempotent **LIFO Compensating Transactions** alongside baseline state restoration |
| **Untested backups ("Schrödinger's Backup")** | Unknown whether backup actually restores until an outage occurs | **Zero-Touch Isolated Recovery Rehearsal** (`ure recovery rehearsal`) restores to a temporary sandbox, runs DB/health checks, measures **RTO**, and emits a SHA-256 certificate |

---

## System Architecture

```mermaid
flowchart TB
    subgraph Clients["Polyglot Clients & AI Agent Hosts"]
        CLI["ure CLI (Human & --json)"]
        PY["Python 3.10+ SDK (Sync & Async)"]
        TS["TypeScript / Node.js 20+ SDK"]
        PHP["PHP 8.1+ SDK (PSR-4)"]
        GO["Go Native SDK (pkg/uresdk)"]
        MCP["AI Agents via MCP (ure mcp serve)"]
    end

    subgraph Core["URE Zero-CGO Static Systems Engine"]
        API["Authenticated HTTP REST v1 / CLI JSON-IPC / MCP Router"]
        POL["Policy & Blast-Radius Guard (WORM, RBAC, Entropy Tripwire)"]
        RES["Explicit State Observer & Path Confinement"]
        CDC["FastCDC Chunker + Zstd + Binary Merkle-DAG Builder"]
        CRY["Crypto Engine (SHA-256 / BLAKE2b-256, Argon2id AEAD, Ed25519)"]
        ORC["12-State WAIJ Recovery Orchestrator & Doctor"]
        SAG["Distributed Saga & LIFO Compensation Coordinator"]
        HLT["Post-Recovery Health Evaluator & Auto-Rollback"]
        REH["Isolated Rehearsal Sandbox & Empirical RTO Estimator"]
        AUD["Hash-Chained Tamper-Evident Audit Ledger & Prometheus Metrics"]
    end

    subgraph Storage["Decoupled Persistence & Protected Targets"]
        META[("Metadata Store: SQLite WAL / PostgreSQL")]
        CAS[("Object CAS: Sharded Local FS / S3 SigV4 Object Lock")]
        TGT[("Protected Targets: Files, Directories, SQLite, PostgreSQL")]
    end

    Clients --> API --> POL
    POL --> RES & CDC & ORC & SAG & REH
    CDC --> CRY --> CAS
    CDC --> META
    ORC --> CRY & HLT & TGT & META
    SAG --> ORC & META
    REH --> CRY & HLT
    POL & CDC & ORC & SAG & REH --> AUD --> META
```

### 12-State Write-Ahead Intent Journal (WAIJ) Recovery State Machine

```mermaid
stateDiagram-v2
    [*] --> INIT
    INIT --> VALIDATING_POLICY
    VALIDATING_POLICY --> VERIFYING_SOURCE
    VERIFYING_SOURCE --> SAFETY_CHECKPOINTED
    SAFETY_CHECKPOINTED --> STAGING_ARTIFACTS
    STAGING_ARTIFACTS --> VERIFYING_STAGED
    VERIFYING_STAGED --> PRE_COMMIT_BARRIER
    PRE_COMMIT_BARRIER --> ATOMIC_SWAPPING
    ATOMIC_SWAPPING --> PROBING_HEALTH
    PROBING_HEALTH --> COMMITTED
    PROBING_HEALTH --> ROLLING_BACK: "Health Probe Failed (Exit 6)"
    ATOMIC_SWAPPING --> ROLLING_BACK: "Swap Error / Doctor Heal"
    ROLLING_BACK --> ROLLED_BACK
    ROLLING_BACK --> QUARANTINED: "Double Fault Preserved for Forensics"
    COMMITTED --> [*]
    ROLLED_BACK --> [*]
```

---

## Feature Status Matrix

Per URE's engineering principle of **Honest Guarantees**, every capability is explicitly graded based on actual compilation and automated verification:

| Subsystem / Capability | Status | Verification Summary |
|---|---|---|
| **FastCDC Gear-Hash Chunker & Binary Merkle-DAG CAS** | `COMPLETE` | Unit, determinism, 98.80% shifted-buffer dedup & benchmarks passing |
| **Zstandard Chunk Compression & Sharded Local Atomic CAS** | `COMPLETE` | Bit-flip corruption detection, decompression caps & atomic rename passing |
| **Cryptographic Agility (`sha256`, `blake2b-256`)** | `COMPLETE` | Full hash validation & cross-algorithm checkpoint tests passing |
| **Envelope AEAD Encryption (`aes-256-gcm`, `xchacha20-poly1305` + Argon2id)** | `COMPLETE` | Per-object wrapped DEKs, AAD digest binding & tamper tests passing |
| **Ed25519 Detached Manifest Signing (`ure keygen`, `--sign-key`)** | `COMPLETE` | Key generation, canonical signing & forged signature rejection passing |
| **12-State WAIJ Recovery Orchestrator & `ure doctor --heal`** | `COMPLETE` | Deterministic chaos fault-injection tests (staging & mid-swap crashes) passing |
| **Post-Recovery Health Evaluators (`http`, `tcp`, `sqlite`, `file_hash`)** | `COMPLETE` | Automatic rollback to pinned safety checkpoint on probe failure (exit `6`) passing |
| **Zero-Touch Isolated Recovery Rehearsal & RTO Certificate** | `COMPLETE` | Ephemeral sandbox assembly, DB check, RTO/throughput & SHA-256 cert passing |
| **Distributed Sagas & LIFO Compensating Transactions (`ure tx`)** | `COMPLETE` | Idempotency keys, `http`/`file_delete`/`sql` compensations & baseline abort passing |
| **WORM Retention Locks & Shannon Entropy-Spike Ransomware Guard** | `COMPLETE` | WORM deletion rejection & high-entropy (`ΔH`) GC freeze tripwire passing |
| **Hash-Chained Tamper-Evident Audit Ledger (`ure audit verify`)** | `COMPLETE` | Row edit, deletion, reordering & secret scrubbing verification passing |
| **SQLite WAL Metadata Store & Online SQLite Resource Adapter** | `COMPLETE` | `VACUUM INTO`, `PRAGMA integrity_check` & corrupt-DB forensic safety passing |
| **Authenticated HTTP REST v1 Daemon (`ure serve`) & Prometheus Metrics** | `COMPLETE` | Loopback default, Bearer auth, rate limiter & `/v1/metrics` tests passing |
| **Embedded MCP JSON-RPC 2.0 Server (`ure mcp serve`) & `ure agent guard`** | `COMPLETE` | All 11 MCP tools & blast-radius deny-glob auto-revert integration tests passing |
| **Python 3.10+ SDK (`RecoveryEngine` & `AsyncRecoveryEngine`)** | `COMPLETE` | Zero runtime deps; live CLI and `ure serve` E2E & demo script passing |
| **TypeScript / Node.js 20+ SDK (`RecoveryEngine`, `AgentSandbox`)** | `COMPLETE` | Zero runtime deps; live CLI and `ure serve` E2E passing |
| **Go Native SDK (`pkg/uresdk`)** | `COMPLETE` | Local embedded & HTTP client parity tests passing |
| **S3-Compatible Object Storage Adapter (AWS SigV4 + Object Lock)** | `PARTIAL` | Pure-Go SigV4 `PUT`/`GET`/`HEAD`/`DELETE`/`ListObjectsV2`; tested against a mock server only, not a live provider |
| **PostgreSQL Metadata & Logical Snapshot Adapter (`pgx/v5`)** | `PARTIAL` | Snapshot/restore tested against PostgreSQL 16 in CI only; metadata backend not covered by tests |
| **PHP 8.1+ SDK (`Ure\RecoveryEngine`, PSR-4)** | `PARTIAL` | Complete strict-typed implementation & static validation; PHPUnit incl. live binary runs in GitHub Actions CI |

---

## Reproducible Benchmarks

One run on an idle machine; results that depend on `fsync` differ by a factor of two and more between runs. Measured on **`12th Gen Intel(R) Core(TM) i5-12450H`** (8 cores / 12 threads), Windows x86_64 (NTFS with full `fsync` durability enabled), Go `1.27.5` (`CGO_ENABLED=0`):

```bash
go test -run=^$ -bench=. -benchmem -benchtime=1s ./internal/chunker ./internal/engine
```

| Benchmark | Throughput | Latency / Op | Allocations | Notes |
|---|---:|---:|---:|---|
| `BenchmarkFastCDC_4MB-12` | **3,237.85 MB/s** | `1.30 ms` | `8 allocs/op` (`11.9 KB`) | Gear-hash rolling CDC chunking |
| `BenchmarkShannonEntropy_1MB-12` | **3,225.32 MB/s** | `0.33 ms` | `0 allocs/op` (`0 B`) | Zero-allocation ransomware entropy scan |
| `BenchmarkVerify_2MB-12` | **928.37 MB/s** | `2.26 ms` | `1,128 allocs/op` | Parallel Zstd decompress + digest check |
| `BenchmarkCheckpointIncremental_2MB-12` | **205.62 MB/s** | `10.20 ms` | `1,073 allocs/op` | Unchanged chunks deduplicated via CAS |
| `BenchmarkRecover_2MB-12` | **20.87 MB/s** | `100.46 ms` | `3,424 allocs/op` | Full WAIJ safety snapshot + staged NTFS `fsync` swap |
| `BenchmarkCheckpointFull_2MB-12` | **8.04 MB/s** | `260.72 ms` | `2,537 allocs/op` | Cold Zstd compress + per-chunk NTFS `fsync` + SQLite WAL commit |

---

## Installation

### Build Single Static Binary From Source (Windows / Linux / macOS — Zero C/C++ Compiler Needed)

```bash
git clone https://github.com/universal-recovery-engine/ure.git
cd ure

# Linux / macOS
CGO_ENABLED=0 go build -trimpath -o bin/ure ./cmd/ure

# Windows (PowerShell)
$env:CGO_ENABLED = "0"
go build -trimpath -o bin/ure.exe ./cmd/ure
```

### Docker & Docker Compose

```bash
docker build -t ure:local .
docker compose up -d
# Optional distributed stack with MinIO Object-Lock & PostgreSQL 17:
docker compose --profile storage --profile postgres up -d
```

See detailed platform guides: [Linux](docs/02-getting-started/linux-installation.md) · [Windows](docs/02-getting-started/windows-installation.md) · [macOS](docs/02-getting-started/macos-installation.md) · [Docker](docs/02-getting-started/docker-installation.md)

---

## 60-Second CLI Quick Start

```bash
# 1. Initialize encrypted & Zstd-compressed workspace
export URE_PASSPHRASE="correct-horse-battery-staple-change-me"
ure init --storage ./.ure --hash blake2b-256 --cipher xchacha20-poly1305 --compression zstd

# 2. Generate Ed25519 signing keys & register explicit resources
ure keygen --out-dir ./.ure/keys
ure resource add --id app-config --kind directory --path ./config --exclude "**/*.tmp"
ure resource add --id app-db --kind sqlite --path ./data/app.db

# 3. Create a signed, WORM-locked checkpoint
ure checkpoint create --label "pre-release-v2.4" --tag env=prod --sign-key ./.ure/keys/ed25519.key --worm-hours 72

# 4. Inspect structural & Shannon-entropy blast radius against live working directory
ure checkpoint list
ure checkpoint diff <checkpoint-id> working

# 5. Run a zero-touch isolated recovery rehearsal (measures RTO without touching live files!)
ure recovery rehearsal <checkpoint-id> --json

# 6. Execute two-phase atomic recovery with mandatory HTTP liveness check (auto-rollbacks on probe failure!)
ure recovery execute <checkpoint-id> --approve --health-http http://127.0.0.1:8080/healthz

# 7. Verify cryptographic audit chain & workspace health
ure audit verify
ure doctor --heal
```

---

## Polyglot SDK Examples

All SDKs support **Direct CLI JSON-IPC mode** (zero daemon required) and **Authenticated HTTP REST v1 Daemon mode** (`endpoint="http://127.0.0.1:8420"`).

### Python 3.10+ (`sdks/python/`)

```python
import asyncio
from ure import AsyncRecoveryEngine


async def deploy_with_automatic_rollback() -> None:
    async with AsyncRecoveryEngine(storage="./.ure", retention=20) as engine:
        await engine.initialize()
        await engine.register_resource("app-config", "directory", "./config")

        async with engine.transaction("v2-config-rollout") as tx:
            await tx.add_compensation(
                name="notify-rollback-webhook",
                kind="http",
                target="https://hooks.internal.example/deployments/reverted",
            )
            # Perform risky migration here; any exception automatically triggers
            # LIFO compensations + two-phase WAIJ atomic restoration!
            report = await engine.verify(tx.checkpoint_id)
            assert report.valid


asyncio.run(deploy_with_automatic_rollback())
```

### TypeScript / Node.js 20+ (`sdks/typescript/`)

```typescript
import { AgentSandbox, RecoveryEngine } from "./sdks/typescript/src/index.ts";

const engine = new RecoveryEngine({ storage: "./.ure" });
await engine.initialize({ hash: "blake2b-256" });
await engine.registerResource({ id: "src", kind: "directory", path: "./src" });

const sandbox = new AgentSandbox(engine, {
  denyGlobs: ["**/.env*", "**/secrets/**"],
  maxDeleted: 3,
  maxEntropyDelta: 1.5,
});

await sandbox.run("autonomous-refactor-42", async () => {
  // Run untrusted code mod or AI tool calls; unauthorized file touches
  // or entropy spikes automatically abort & revert workspace changes!
});
await engine.close();
```

### PHP 8.1+ (`sdks/php/`)

```php
<?php
declare(strict_types=1);

use Ure\RecoveryEngine;

$engine = new RecoveryEngine(storage: './.ure', retention: 15);
$engine->initialize();
$engine->registerResource(id: 'config', kind: 'directory', path: './config');

$engine->withTransaction('schema-cutover', function ($tx) use ($engine): void {
    $rehearsal = $engine->rehearsal($tx->checkpointId);
    if (!($rehearsal['passed'] ?? false)) {
        throw new RuntimeException('Recovery rehearsal failed');
    }
});
```

---

## AI Agent Safety & Model Context Protocol (MCP)

URE provides native containment for autonomous coding assistants (**Antigravity**, **Cursor**, **Codex**):

1. **Wrap any autonomous CLI agent in a deterministic blast-radius sandbox**:
   ```bash
   ure agent guard \
     --label "ai-refactor" \
     --deny-glob "**/.env*" \
     --deny-glob ".github/workflows/**" \
     --max-deleted 5 \
     --max-entropy-delta 1.2 \
     --auto-revert=true \
     -- python run_autonomous_agent.py
   ```
2. **Connect via MCP (`mcp_config.json`)**:
   ```json
   {
     "mcpServers": {
       "ure": {
         "command": "ure",
         "args": ["--storage", "./.ure", "mcp", "serve"]
       }
     }
   }
   ```
   Exposes 11 deterministic MCP tools (`ure_status`, `ure_resource_list`, `ure_resource_add`, `ure_checkpoint_create`, `ure_checkpoint_list`, `ure_checkpoint_diff`, `ure_checkpoint_verify`, `ure_recovery_plan`, `ure_recovery_rehearsal`, `ure_recovery_execute`, `ure_audit_verify`).

---

## Documentation Directory

### Flagship Guides
- **English Documentation**: `docs/` (87 technical guides + 12 ADRs)
- **Türkçe Dokümantasyon (Turkish Suite)**: [`README.tr.md`](README.tr.md) & [`docs/tr/INDEX.md`](docs/tr/INDEX.md)

### English Technical Library (`docs/`)
1. **Overview**: [Introduction](docs/01-overview/introduction.md) · [Philosophy](docs/01-overview/philosophy.md) · [Use Cases](docs/01-overview/use-cases.md) · [Non-Goals](docs/01-overview/non-goals.md) · [Limitations](docs/01-overview/limitations.md)
2. **Getting Started**: [Installation](docs/02-getting-started/installation.md) · [Linux](docs/02-getting-started/linux-installation.md) · [Windows](docs/02-getting-started/windows-installation.md) · [macOS](docs/02-getting-started/macos-installation.md) · [Docker](docs/02-getting-started/docker-installation.md) · [First Project](docs/02-getting-started/first-project.md) · [First Checkpoint](docs/02-getting-started/first-checkpoint.md) · [First Recovery](docs/02-getting-started/first-recovery.md)
3. **Architecture**: [System Architecture](docs/03-architecture/system-architecture.md) · [Core Engine](docs/03-architecture/core-engine.md) · [Checkpoint Engine](docs/03-architecture/checkpoint-engine.md) · [Recovery Orchestrator](docs/03-architecture/recovery-orchestrator.md) · [Integrity Engine](docs/03-architecture/integrity-engine.md) · [Storage Layer](docs/03-architecture/storage-layer.md) · [Adapter System](docs/03-architecture/adapter-system.md) · [Execution Lifecycle](docs/03-architecture/execution-lifecycle.md)
4. **SDK Guides**: [Overview](docs/04-sdk/sdk-overview.md) · [Python](docs/04-sdk/python.md) · [Node.js / TypeScript](docs/04-sdk/nodejs.md) · [PHP](docs/04-sdk/php.md) · [SDK Consistency](docs/04-sdk/sdk-consistency.md) · [Error Handling](docs/04-sdk/error-handling.md)
5. **CLI Reference**: [CLI Installation](docs/05-cli/installation.md) · [Commands](docs/05-cli/commands.md) · [Configuration](docs/05-cli/configuration.md) · [Automation](docs/05-cli/automation.md)
6. **Integrations**: [Filesystem](docs/06-integrations/filesystem.md) · [SQLite](docs/06-integrations/sqlite.md) · [PostgreSQL](docs/06-integrations/postgresql.md) · [Docker](docs/06-integrations/docker.md) · [S3-Compatible Storage](docs/06-integrations/s3-compatible-storage.md) · [AI Agents & MCP](docs/06-integrations/ai-agents.md) · [CI/CD](docs/06-integrations/ci-cd.md)
7. **Recovery Strategies**: [Checkpoint Strategies](docs/07-recovery/checkpoint-strategies.md) · [Incremental Recovery](docs/07-recovery/incremental-recovery.md) · [Transaction Recovery](docs/07-recovery/transaction-recovery.md) · [Distributed Recovery](docs/07-recovery/distributed-recovery.md) · [Compensating Transactions](docs/07-recovery/compensating-transactions.md) · [Recovery Rehearsal](docs/07-recovery/recovery-rehearsal.md) · [Retention](docs/07-recovery/retention.md)
8. **Security & Cryptography**: [Threat Model](docs/08-security/threat-model.md) · [Cryptographic Design](docs/08-security/cryptographic-design.md) · [Encryption](docs/08-security/encryption.md) · [Authentication](docs/08-security/authentication.md) · [Authorization](docs/08-security/authorization.md) · [Secure Restoration](docs/08-security/secure-restoration.md) · [Ransomware Resilience](docs/08-security/ransomware-resilience.md) · [Security Best Practices](docs/08-security/security-best-practices.md)
9. **Operations**: [Production Deployment](docs/09-operations/production-deployment.md) · [Backup Strategy](docs/09-operations/backup-strategy.md) · [Monitoring](docs/09-operations/monitoring.md) · [Logging](docs/09-operations/logging.md) · [Troubleshooting](docs/09-operations/troubleshooting.md) · [Disaster Recovery](docs/09-operations/disaster-recovery.md) · [Performance Tuning](docs/09-operations/performance-tuning.md)
10. **Development**: [Setup](docs/10-development/development-setup.md) · [Building](docs/10-development/building.md) · [Testing](docs/10-development/testing.md) · [Debugging](docs/10-development/debugging.md) · [Coding Standards](docs/10-development/coding-standards.md) · [Adding Adapters](docs/10-development/adding-adapters.md) · [Adding SDKs](docs/10-development/adding-sdks.md) · [Protocol Development](docs/10-development/protocol-development.md)
11. **Reference**: [HTTP REST v1 API](docs/11-reference/api-reference.md) · [Configuration](docs/11-reference/configuration-reference.md) · [CLI Reference](docs/11-reference/cli-reference.md) · [Error & Exit Codes](docs/11-reference/error-codes.md) · [Environment Variables](docs/11-reference/environment-variables.md) · [Compatibility Matrix](docs/11-reference/compatibility-matrix.md) · [Glossary](docs/11-reference/glossary.md)
12. **Walkthrough Examples**: [Simple Python App](docs/12-examples/simple-python-app.md) · [Node.js API](docs/12-examples/nodejs-api.md) · [PHP Application](docs/12-examples/php-application.md) · [Database Migration](docs/12-examples/database-migration.md) · [Docker Deployment](docs/12-examples/docker-deployment.md) · [AI Agent Workspace](docs/12-examples/ai-agent-workspace.md) · [Failed Deployment](docs/12-examples/failed-deployment.md) · [Recovery Rehearsal](docs/12-examples/recovery-rehearsal.md)
13. **Design Specs & ADRs**: [Protocol Specification](docs/13-design/protocol-specification.md) · [Checkpoint Format](docs/13-design/checkpoint-format.md) · [Manifest Format](docs/13-design/manifest-format.md) · [Recovery State Machine](docs/13-design/recovery-state-machine.md) · [Architecture Decision Records (ADR-001 to ADR-012)](docs/13-design/architecture-decisions/ADR-001-zero-cgo-go-systems-core.md)

### Türkçe Dokümantasyon Kütüphanesi (`docs/tr/`)
- [Türkçe Ana Kılavuz (`README.tr.md`)](README.tr.md) · [Dokümantasyon Haritası](docs/tr/INDEX.md) · [01 Genel Bakış](docs/tr/01-genel-bakis.md) · [02 Hızlı Başlangıç](docs/tr/02-hizli-baslangic.md) · [03 Mimari ve Protokol](docs/tr/03-mimari-ve-protokol.md) · [04 CLI Rehberi](docs/tr/04-cli-rehberi.md) · [05 SDK Rehberi](docs/tr/05-sdk-rehberi.md) · [06 Yapay Zeka Ajan Koruması & MCP](docs/tr/06-yapay-zeka-ajan-korumasi-mcp.md) · [07 Güvenlik ve Kriptografi](docs/tr/07-guvenlik-ve-kriptografi.md) · [08 Veritabanı ve Depolama Adaptörleri](docs/tr/08-veritabani-ve-depolama-adaptorleri.md) · [09 Kurtarma Provası ve Saga](docs/tr/09-kurtarma-provasi-ve-saga.md) · [10 Üretim Operasyonları ve Sorun Giderme](docs/tr/10-uretim-operasyonlari-ve-sorun-giderme.md)

---

## Security Notice

- **Never store `URE_PASSPHRASE`, `URE_MASTER_KEY`, or Ed25519 private signing keys inside the same bucket or directory as recovery objects in production.**
- `ure serve` binds strictly to `127.0.0.1:8420` by default and enforces constant-time Bearer token authentication (`URE_API_TOKEN` or `0600` `<storage>/api.token`). Always configure TLS (`--tls-cert`, `--tls-key`) before exposing `ure serve` across non-loopback interfaces.
- Please review [`SECURITY.md`](SECURITY.md) for our threat model, cryptographic guarantees, ransomware defense posture, and responsible vulnerability disclosure process.

---

## Contributing & Governance

Contributions are welcome! Please read [`CONTRIBUTING.md`](CONTRIBUTING.md), [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md), and [`ROADMAP.md`](ROADMAP.md) before opening a pull request.

---

## License

Licensed under the **Apache License, Version 2.0**. See [`LICENSE`](LICENSE) for the full text.
