# ADR-002: Language-Independent Wire & Storage Protocol

- **Status**: Accepted
- **Date**: 2026-12-27
- **Deciders**: URE Architecture Maintainers

## Context

If URE's on-disk snapshots, SDK communications, or AI agent integrations depended on language-specific binary serialization (such as Go `gob`, Python `pickle`, or PHP `serialize`), backups would become tightly coupled to one runtime version and impossible to verify or restore from polyglot environments or future alternative engines.

## Decision

Standardize **URE Protocol v1** across five open, language-independent boundaries:

1. **Canonical Storage Layout**: Deterministic filesystem tree (`config.json`, `metadata.db`, `objects/<algo>/<2hex>/<2hex>/<digest>`, `manifests/<id>.json` + `.sig`, `staging/<op_id>/`, `journal/<op_id>.json`, `keys/`).
2. **Self-Describing JSON Manifests & Journals**: UTF-8 JSON with sorted keys, normalized POSIX `/` paths, RFC 3339 UTC timestamps, and prefixed digests (`sha256:...`, `blake2b-256:...`).
3. **CLI JSON Contract**: Global `--json` flag emitting strictly machine-readable JSON on `stdout` and standardized exit codes `0..7`.
4. **HTTP REST v1 API**: JSON endpoints under `/v1/*` authenticated by `Authorization: Bearer <token>` (except unauthenticated `GET /v1/healthz`), plus Prometheus `/v1/metrics`.
5. **MCP JSON-RPC 2.0 over stdio**: Exact 11 deterministic tool names (`ure_status` .. `ure_audit_verify`).

## Alternatives Considered

- **Go-only embedded library (`gob` + internal structs)**: Rejected—blocks Python, Node.js, PHP, and future Rust engines.
- **gRPC / Protobuf mandatory daemon**: Rejected as primary zero-setup contract—adds heavy codegen tooling and prevents zero-daemon single-binary CLI-IPC workflows.
- **Proprietary binary manifest format**: Rejected—harms auditability, forensics, and clean-room recovery during disasters.

## Consequences

### Positive
- Python, TypeScript/Node.js, PHP, and Go SDKs stay tiny with zero heavy runtime dependencies.
- Operators can inspect manifests and WAIJ journals with standard tools (`jq`, `cat`, `sqlite3 ?mode=ro`) during emergencies.
- Enables a future Rust implementation passing identical v1 conformance vectors.

### Negative
- JSON manifests consume more bytes than compact binary protobuf/CBOR encodings (mitigated by chunk deduplication and optional filesystem/gzip transport).
- Schema changes require disciplined versioning and ADRs.
