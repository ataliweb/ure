# Introduction to Universal Recovery Engine (URE)

**Universal Recovery Engine (URE)** is an open-source, self-hosted, language-independent state capture and crash-only recovery infrastructure designed for software applications, CI/CD pipelines, database migration workflows, and autonomous AI agent sandboxes.

Unlike ad-hoc backup scripts or opaque cloud-only snapshot services, URE embeds directly into developer workflows and runtime environments through a single Zero-CGO static binary (`ure`), an authenticated local HTTP REST v1 daemon (`ure serve`), a Model Context Protocol stdio server (`ure mcp serve`), and polyglot SDKs for Go, Python, TypeScript/Node.js, and PHP.

## The Problem URE Solves

Modern engineering teams frequently execute high-risk state mutations:

- Automated schema migrations against SQLite or PostgreSQL databases.
- Multi-step software upgrades modifying configuration trees, binaries, and asset directories.
- Autonomous AI coding agents applying bulk edits, refactors, and shell commands across repositories.
- Containerized deployments that pass build checks but fail runtime liveness probes.
- Distributed workflows combining local disk changes with external HTTP or SQL side effects.

When these operations fail halfway through—or worse, crash with `SIGKILL` or power loss during a naive rollback—teams face **torn state**: half-old, half-new files, corrupted indexes, missing audit trails, and untested backups that silently fail under stress.

URE treats recovery as a **first-class, deterministic, verifiable engineering primitive** rather than an emergency shell script written at 03:00.

## Core Capabilities

| Capability | Technical Mechanism | Guarantee |
| --- | --- | --- |
| **Deduplicated State Capture** | Gear-hash FastCDC (`16 KiB`–`256 KiB`, avg `64 KiB`) + Zstandard + Merkle manifests | Byte-accurate incremental snapshots with constant bounded memory |
| **Cryptographic Integrity** | Agile digests (`sha256` default, `blake2b-256`) + optional detached Ed25519 signatures | Detects bit-rot, tampering, and forged manifests before restore |
| **Confidentiality at Rest** | Envelope AEAD (`aes-256-gcm` or `xchacha20-poly1305`) with per-object 256-bit DEKs | Protects CAS chunks independently from external KEKs |
| **Crash-Only Atomic Recovery** | Write-Ahead Intent Journal (WAIJ) + isolated `.ure/staging/<op_id>/` + safety checkpoint pinning | Survives mid-restore interruption via `ure doctor --heal` |
| **Automated Health Rollback** | HTTP, TCP, and SQLite post-swap probes | Auto-reverts to pinned pre-recovery checkpoint on failure (exit code `6`) |
| **Isolated Rehearsal** | Zero-touch sandbox restore + verification + empirical RTO measurement | Proves recoverability without mutating live production state |
| **Distributed Sagas** | Transaction scopes with ordered `http`, `file_delete`, and `sql` compensations | Explicit reverse-order compensation for external side effects |
| **AI Agent Containment** | Native MCP JSON-RPC 2.0 server (`ure mcp serve`) + `ure agent guard` | Deterministic glob, deletion-count, and Shannon entropy (`ΔH`) guardrails |
| **Ransomware Resilience** | WORM retention locks (`--worm-hours`), `immutable_globs`, entropy tripwires, S3 Object Lock design | Prevents silent pruning and detects anomalous mass encryption |
| **Tamper-Evident Auditing** | Hash-chained append-only audit ledger (`ure audit verify`, `ure audit export`) | Cryptographically flags modified, deleted, or reordered records |

## High-Level Architecture

```mermaid
flowchart TB
    subgraph Clients["Clients & Hosts"]
        CLI["ure CLI"]
        PY["Python SDK"]
        TS["TypeScript / Node.js SDK"]
        PHP["PHP SDK"]
        GO["Go SDK (pkg/uresdk)"]
        MCP["AI Agent / IDE (MCP stdio)"]
    end

    subgraph Engine["URE Core Engine (Zero-CGO Static Binary)"]
        ROUTER["CLI IPC / HTTP REST v1 / MCP Router"]
        POLICY["Policy, WORM & Entropy Guard"]
        CHECK["FastCDC Merkle-DAG Checkpoint Engine"]
        WAIJ["WAIJ Two-Phase Recovery Orchestrator & Saga Engine"]
        CRYPTO["Integrity, Ed25519 & Envelope AEAD"]
        HEALTH["Post-Recovery Health Evaluator"]
        REH["Isolated Rehearsal Sandbox"]
        AUDIT["Hash-Chained Audit Ledger"]
    end

    subgraph Storage["Separated Storage & Targets"]
        META[("metadata.db (SQLite WAL)")]
        CAS[("objects/<algo>/<p1>/<p2>/<digest>")]
        TARGETS[("Registered Resources: Files, Dirs, SQLite, PostgreSQL")]
    end

    Clients --> ROUTER
    ROUTER --> POLICY
    POLICY --> CHECK & WAIJ & REH
    CHECK --> CRYPTO --> CAS
    CHECK --> META
    WAIJ --> CRYPTO & HEALTH & TARGETS & META
    REH --> CRYPTO & HEALTH
    POLICY & CHECK & WAIJ & REH --> AUDIT --> META
```

## Five-Minute Mental Model

1. **Initialize** a workspace with `ure init` (creates `./.ure` with `config.json`, `metadata.db`, and CAS directories).
2. **Register** explicit resources with `ure resource add` (URE never silently scans outside registered boundaries).
3. **Checkpoint** known-good state with `ure checkpoint create --label "pre-deploy"`.
4. **Mutate safely** inside a transaction (`ure tx begin` / `tx compensate` / `tx commit` or `abort`), an SDK context manager, or `ure agent guard`.
5. **Rehearse & recover** using `ure recovery plan <id>`, `ure recovery rehearsal <id>`, and `ure recovery execute <id> --approve`.

## Zero SaaS Lock-In

URE operates completely air-gapped with zero mandatory cloud accounts, phone-home telemetry, subscription gates, or external control planes. Every artifact on disk follows the open [URE v1 Storage & Wire Protocol Specification](../13-design/protocol-specification.md).

## Next Steps

- Read [Design Philosophy](philosophy.md) to understand the invariants behind URE.
- Review [Non-Goals](non-goals.md) and [Limitations](limitations.md) for honest engineering boundaries.
- Jump straight into [Installation](../02-getting-started/installation.md) and [Your First Checkpoint](../02-getting-started/first-checkpoint.md).
