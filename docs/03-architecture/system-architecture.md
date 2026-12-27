# System Architecture

Universal Recovery Engine (URE) uses a strictly layered, modular, Zero-CGO architecture designed to separate **control interfaces**, **policy enforcement**, **state capture**, **crash-only recovery orchestration**, **cryptography**, **metadata indexing**, and **immutable object storage**.

## Architectural Layers

```mermaid
flowchart TB
    subgraph L1["Layer 1: Interfaces & Clients"]
        CLI["CLI (cmd/ure)"]
        HTTP["HTTP REST v1 Daemon (ure serve)"]
        MCP["MCP JSON-RPC 2.0 Server (ure mcp serve)"]
        SDK["Polyglot SDKs (Go / Python / TS / PHP)"]
    end

    subgraph L2["Layer 2: Governance & Telemetry"]
        LOCK["Workspace Lock Manager (workspace.lock)"]
        POL["Policy-as-Code, WORM & Entropy Guard"]
        AUD["Hash-Chained Audit Ledger"]
        MET["Prometheus Exporter (/v1/metrics) & Scrubbed Logs"]
    end

    subgraph L3["Layer 3: Core Engines"]
        OBS["Explicit Resource Observer"]
        CHK["FastCDC Merkle-DAG Checkpoint Engine"]
        ORC["WAIJ Two-Phase Recovery Orchestrator"]
        SAGA["Distributed Saga Coordinator"]
        REH["Isolated Rehearsal Sandbox"]
        HLT["Post-Recovery Health Evaluator"]
        DOC["Doctor & Journal Reconciler"]
    end

    subgraph L4["Layer 4: Cryptography & Compression"]
        HASH["Hash Agility (SHA-256 / BLAKE2b-256)"]
        SIG["Ed25519 Detached Manifest Signing"]
        AEAD["Envelope AEAD (AES-256-GCM / XChaCha20-Poly1305)"]
        ZSTD["Zstandard Streaming Compressor"]
    end

    subgraph L5["Layer 5: Separated Storage & Adapters"]
        META[("SQLite WAL Metadata Store (metadata.db)")]
        CAS[("Sharded Filesystem CAS / S3-Compatible Target")]
        FS["Filesystem Adapter (POSIX / Windows NTFS)"]
        SQLITE["SQLite Resource Adapter"]
        PG["PostgreSQL Resource Adapter"]
    end

    L1 --> LOCK --> POL
    POL --> OBS & CHK & ORC & SAGA & REH & DOC
    CHK --> ZSTD --> AEAD --> HASH --> CAS
    CHK --> SIG
    CHK --> META
    ORC --> HLT & AEAD & HASH & FS & SQLITE & PG & META
    SAGA --> ORC & META
    REH --> HLT & AEAD & HASH & CAS
    POL & CHK & ORC & SAGA & REH --> AUD --> META
    L2 --> MET
```

## Key Architectural Invariants

1. **Separated Metadata and Content-Addressed Objects**: Operational queries (listing checkpoints, filtering tags, verifying audit chain, checking WORM expiry) execute against `metadata.db` (SQLite WAL) without touching immutable chunk blobs inside `objects/`.
2. **Immutable Checkpoints, Mutable Working State**: Once sealed, a manifest file (`manifests/<checkpoint_id>.json`) and its referenced chunks are never mutated in place. Deleting a checkpoint marks its metadata row removed and leaves chunk reclamation exclusively to mark-and-sweep `ure gc`.
3. **Fail-Closed Verification**: Any integrity mismatch, missing chunk, AEAD authentication tag failure, or invalid Ed25519 signature immediately halts staging/swapping with exit code `4` (`ERR_INTEGRITY` / `ERR_SIGNATURE` / `ERR_CRYPTO`).
4. **Journal Before Mutation**: No recovery step modifies a registered live resource path until the Write-Ahead Intent Journal (`journal/<op_id>.json`) records the operation state durably on disk.
5. **Single-Binary Portability**: Compiling with `CGO_ENABLED=0` produces a self-contained static binary implementing the open **URE v1 protocol** (`docs/13-design/protocol-specification.md`), allowing future wire-compatible engines (e.g., Rust) to interoperate directly with existing workspaces.

## Trust Boundaries

```mermaid
flowchart LR
    UNTRUSTED["Untrusted Inputs: AI Agents, CLI Args, Working Files, Imported Manifests"]
    BOUNDARY["Validation Boundary: Canonical Path Confinement, Auth Token Check, Policy Engine, Signature Verification"]
    TRUSTED["Trusted Core: WAIJ Orchestrator, Crypto Primitives, Audit Ledger, CAS Store"]

    UNTRUSTED -->|"Untrusted bytes & paths"| BOUNDARY
    BOUNDARY -->|"Validated intent & verified chunks"| TRUSTED
```

- **External callers** (`ure serve` HTTP clients, MCP stdio hosts, child commands under `ure agent guard`) are treated as untrusted until authenticated and policy-checked.
- **Working files** are treated as arbitrary untrusted bytes (never executed; symlink escapes rejected).
- **Backup manifests** are treated as untrusted until hashes (and optional Ed25519 signatures) validate; manifests can never specify shell commands.

## Module Map

| Directory | Responsibility |
| --- | --- |
| [Core Engine](core-engine.md) | Config loading, locking, startup crash detection, dependency wiring |
| [Checkpoint Engine](checkpoint-engine.md) | Gear-hash FastCDC chunking, Zstd compression, Merkle manifest sealing, diffing, GC |
| [Recovery Orchestrator](recovery-orchestrator.md) | 12-state WAIJ journal, safety checkpoints, staging, atomic swap, health rollback, Sagas |
| [Integrity Engine](integrity-engine.md) | SHA-256 / BLAKE2b-256 agility, Ed25519 signing, Envelope AEAD, audit hash chain |
| [Storage Layer](storage-layer.md) | Canonical `<storage>` layout, SQLite WAL schema, sharded CAS, S3 design |
| [Adapter System](adapter-system.md) | Resource adapters (`file`, `directory`, `sqlite`, `postgres`, `custom`) and health probes |
| [Execution Lifecycle](execution-lifecycle.md) | End-to-end request flow across CLI, HTTP REST v1, and MCP JSON-RPC 2.0 |
