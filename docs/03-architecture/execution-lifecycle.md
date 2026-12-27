# Execution Lifecycle

This document traces an end-to-end operation through URE's shared execution pipeline regardless of whether it was triggered via the **CLI**, **HTTP REST v1 daemon**, **MCP JSON-RPC 2.0 server**, or a **polyglot SDK**.

## Unified Request Pipeline

```mermaid
flowchart LR
    REQ["Request (CLI / HTTP / MCP / SDK)"] --> PARSE["1. Parse & Validate Inputs (Exit 2 / HTTP 400)"]
    PARSE --> AUTH["2. Authenticate (HTTP Bearer token; constant-time compare)"]
    AUTH --> LOCK["3. Lock Mode (Read-only vs Exclusive workspace.lock)"]
    LOCK --> POL["4. Policy Gate (Approval, Rate Limit, WORM, Signed, Glob)"]
    POL --> EXEC["5. Execute Core Engine / WAIJ State Machine"]
    EXEC --> AUDIT["6. Append Hash-Chained Audit Entry"]
    AUDIT --> EMIT["7. Emit Scrubbed JSON / Human / MCP Output + Exit Code (0..7)"]
```

## Lifecycle Comparison Across Transports

| Stage | CLI (`ure ...`) | HTTP Daemon (`ure serve`) | MCP (`ure mcp serve`) |
| --- | --- | --- | --- |
| **Input Framing** | `argv` flags + global `--storage`, `--json`, `--quiet`, `--verbose` | JSON request body + URL path params (`/v1/...`) | JSON-RPC 2.0 lines over `stdin` (`tools/call`) |
| **Authentication** | OS filesystem permissions on `<storage>` | `Authorization: Bearer <token>` (except `GET /v1/healthz`) | Host process stdio trust boundary |
| **Concurrency** | Atomic `<storage>/workspace.lock` (fail-fast exit `7`) | Serializes writers via `workspace.lock`; allows concurrent reads | Serializes tool mutations via `workspace.lock` |
| **Telemetry** | Optional `--verbose` structured logs to `stderr` | Scrubbed access/error logs + `GET /v1/metrics` Prometheus counters | Logs strictly to `stderr` (never polluting `stdout` JSON-RPC stream) |
| **Result Encoding** | Human table or `--json` stdout + exit code `0..7` | HTTP status + JSON body | JSON-RPC 2.0 `result` (with `content`) or `error` |

## Detailed Trace: `ure recovery execute <id> --approve`

1. **Flag Parsing**: Global `--storage` and `--json` resolved; checkpoint ID and optional health probe flags validated (`--health-http`, `--health-tcp`, `--health-sqlite`). Invalid URLs or unknown flags return exit `2`.
2. **Workspace Lock**: Acquires `<storage>/workspace.lock`. If another writer holds it, returns exit `7` (`ERR_LOCKED`).
3. **Journal Creation (`INIT`)**: Generates `<op_id>` and writes `<storage>/journal/<op_id>.json` with `fsync`.
4. **Policy Validation (`VALIDATING_POLICY`)**: Checks `require_approval`, `max_recoveries_per_hour`, `require_signed`, and `immutable_globs`. Failure exits `5` (`ERR_POLICY` / `ERR_APPROVAL_REQUIRED`).
5. **Manifest Verification (`VERIFYING_MANIFEST`)**: Loads manifest, checks Merkle root, verifies optional Ed25519 signature. Failure exits `4`.
6. **Safety Baseline (`SAFETY_CHECKPOINT`)**: Captures `pre_recovery_checkpoint_id` (unless `--skip-safety`) and pins it inside the journal.
7. **Staging (`STAGING_CHUNKS` -> `VERIFYING_STAGED`)**: Streams chunks from CAS, decrypts (if AEAD), decompresses (if Zstd), verifies plaintext digests, writes files into `<storage>/staging/<op_id>/`, verifies path confinement and final hashes.
8. **Swap (`ATOMIC_SWAPPING`)**: Replaces live targets with verified staged files.
9. **Health Verification (`PROBING_HEALTH`)**: Executes every configured probe sequentially with timeouts.
10. **Commit or Rollback**:
    - On probe success: Deletes staging directory, appends `COMMITTED` to journal, appends audit ledger entry, updates `history`, releases `workspace.lock`, exits `0`.
    - On probe failure: Transitions journal to `ROLLING_BACK`, restores pinned `pre_recovery_checkpoint_id`, appends `ROLLED_BACK` to journal and audit ledger, releases lock, exits `6` (`ERR_HEALTH_CHECK_FAILED`).

## `stdout` / `stderr` Hygiene

- In `--json` mode, **`stdout` contains strictly valid JSON**—warnings and verbose logs route exclusively to `stderr`.
- In `ure mcp serve`, **`stdout` contains strictly JSON-RPC 2.0 protocol frames**—diagnostics never leak onto `stdout`.

## Related Documents

- [API Reference](../11-reference/api-reference.md)
- [Error Codes](../11-reference/error-codes.md)
- [Protocol Specification](../13-design/protocol-specification.md)
