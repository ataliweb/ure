# ADR-010: Dual-Mode SDK Transport (CLI-IPC and HTTP REST v1)

- **Status**: Accepted
- **Date**: 2026-12-27
- **Deciders**: URE Architecture Maintainers

## Context

Polyglot developers integrate URE into two very different environments:
- **Zero-daemon workflows** (CLI scripts, CI/CD jobs, desktop utilities, local migration hooks) where managing a persistent background HTTP server is unnecessary operational friction.
- **Persistent service workflows** (Node.js/Python/PHP web apps, container sidecars, Prometheus-monitored daemons) where spawning a fresh OS process for every status/checkpoint call adds latency and weakens worker privilege isolation.

Compiling Go shared libraries (`cgo` `-buildmode=c-shared`) into Python/Node/PHP native extensions would destroy URE's Zero-CGO portability and break across OS/ABI versions.

## Decision

Provide **Dual-Mode Transport** across all polyglot SDKs (Python, TypeScript/Node.js, PHP, Go):

1. **Mode A — CLI-IPC**: SDK executes the static `ure` binary with `--json` via safe structured `argv` arrays (`shell=false`), parsing `stdout` strictly as JSON and mapping exit codes `0..7` directly to SDK error types.
2. **Mode B — HTTP REST v1**: SDK communicates with a persistent `ure serve` daemon (`127.0.0.1:8420` default, optional TLS) using `Authorization: Bearer <token>` and standard library HTTP clients (`urllib` / native `fetch` / PHP stream/curl).

Both modes expose identical semantic methods (`initialize`, `register_resource`, `checkpoint`, `verify`, `diff`, `plan_recovery`, `recover`, `rehearsal`, `begin_transaction`, `verify_audit`, `health_check`, `close`) with **zero mandatory third-party runtime dependencies** in Python/TypeScript/PHP.

## Alternatives Considered

- **Native C-shared bindings (`cgo` + ctypes/FFI/N-API/PHP ext)**: Rejected—breaks Zero-CGO builds, complicates cross-platform wheel/npm/pecl distribution, risks memory corruption across language boundaries.
- **HTTP daemon only**: Rejected—forces simple CLI migration scripts and one-shot CI jobs to supervise a background process.
- **CLI subprocess only**: Rejected—penalizes high-frequency web/sidecar callers and lacks `/v1/metrics` scraping and privilege separation between PHP-FPM/web workers and signing keys.

## Consequences

### Positive
- Seamless graduation from zero-daemon dev scripts to supervised `ure serve` sidecars without rewriting application logic.
- Zero ABI breakage across Python, Node.js, and PHP upgrades.
- Clean privilege separation under HTTP mode (web workers need only the Bearer token, not OS write ownership over `<storage>/keys/`).

### Negative
- SDKs must maintain small thin client adapters for both CLI-IPC and HTTP REST v1 mappings (kept simple by identical JSON payloads and v1 contract tests).
- CLI-IPC mode incurs OS process spawn overhead per call.
