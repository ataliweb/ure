# Core Engine Architecture

The URE Core Engine (`internal/` wired by `cmd/ure`) coordinates configuration resolution, workspace locking, crash detection, dependency injection, graceful shutdown, and structured error/exit-code mapping across all interfaces (CLI, HTTP REST v1 daemon, MCP server, and Go SDK).

## Configuration Precedence

Every command resolves configuration deterministically in strict precedence order (highest wins):

1. **Explicit CLI flags** (e.g., `--storage`, `--json`, `--quiet`, `--verbose`, `--addr`, `--token-env`).
2. **Environment variables** (`URE_STORAGE`, `URE_API_TOKEN`, `URE_PASSPHRASE`, `URE_MASTER_KEY_FILE`, `URE_LOG_LEVEL`, etc.).
3. **Workspace configuration file** (`<storage>/config.json`).
4. **Built-in safe defaults** (`storage=./.ure`, `hash=sha256`, `cipher=none`, `compression=zstd`, `addr=127.0.0.1:8420`).

See [`docs/11-reference/configuration-reference.md`](../11-reference/configuration-reference.md) and [`docs/11-reference/environment-variables.md`](../11-reference/environment-variables.md) for the full matrix.

## Workspace Locking (`workspace.lock`)

Mutating operations (`resource add/remove`, `checkpoint create/tag/delete`, `gc`, `recovery execute`, `tx begin/compensate/commit/abort`, `policy set`, `doctor --heal`) acquire an exclusive atomic lockfile at `<storage>/workspace.lock`.

The lockfile records:
- Process ID (`pid`)
- Host identifier (where applicable)
- Operation label / command name
- UTC acquisition timestamp (RFC 3339)

### Contention Behavior

- Lock acquisition uses atomic exclusive file creation (`O_CREATE|O_EXCL`).
- If `workspace.lock` already exists and is actively held, the competing invocation **fails fast with exit code `7` (`ERR_LOCKED`)** rather than blocking indefinitely or interleaving state mutations.
- Read-only queries (`status`, `resource list`, `checkpoint list/inspect/diff/verify`, `history`, `audit list/verify`, `recovery plan`) run without holding the exclusive write lock, taking advantage of SQLite WAL concurrent readers.
- Stale lockfiles left behind by crashed processes (`SIGKILL` / power loss) are diagnosed and safely cleared via `ure doctor --heal` only after confirming the recorded PID is no longer active.

## Startup Crash Detection & Reconciliation

Before executing mutating recovery commands, the core engine scans `<storage>/journal/*.json` for non-terminal records (states other than `COMMITTED`, `ROLLED_BACK`, or `ABORTED`). When an incomplete journal is detected:
- `ure status` flags the pending journal count and recommends `ure doctor --heal`.
- `ure doctor` inspects each incomplete journal and reports exact phase, pinned `pre_recovery_checkpoint_id`, and orphaned staging directories.
- `ure doctor --heal` executes deterministic reconciliation without blindly deleting safety baselines.

## Structured Error Taxonomy

Internal packages emit typed domain errors carrying:
- Machine-readable error code (`ERR_INTEGRITY`, `ERR_WORM_LOCKED`, `ERR_LOCKED`, etc.)
- Mapped canonical CLI exit code (`0..7`)
- Mapped HTTP status code for `ure serve` (`400`, `401`, `403`, `404`, `409`, `422`, `423`, `500`, etc.)
- Human-readable message scrubbed of secrets

## Graceful Shutdown & Signal Handling

Both `ure serve` and `ure mcp serve` listen for `SIGINT` and `SIGTERM`, propagating Go `context.Context` cancellation across:
- In-flight HTTP requests (graceful drain window).
- Active FastCDC chunk streaming (avoiding half-committed manifests; temp files cleaned up).
- SQLite WAL checkpoint/close and `workspace.lock` release on clean exit.
