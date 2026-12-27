# Core Engine Architecture

The URE Core Engine (`internal/` wired by `cmd/ure`) coordinates configuration resolution, workspace locking, crash detection, dependency injection, graceful shutdown, and structured error/exit-code mapping across all interfaces (CLI, HTTP REST v1 daemon, MCP server, and Go SDK).

## Configuration Precedence

Every command resolves configuration deterministically in strict precedence order (highest wins):

1. **Explicit CLI flags** (e.g., `--storage`, `--json`, `--quiet`, `--verbose`, `--addr`, `--token-env`).
2. **Environment variables** (`URE_STORAGE`, `URE_API_TOKEN`, `URE_PASSPHRASE`, `URE_MASTER_KEY_FILE`, etc.).
3. **Workspace configuration file** (`<storage>/config.json`).
4. **Built-in safe defaults** (`storage=./.ure`, `hash=sha256`, `cipher=none`, `compression=zstd`, `addr=127.0.0.1:8420`).

See [`docs/11-reference/configuration-reference.md`](../11-reference/configuration-reference.md) and [`docs/11-reference/environment-variables.md`](../11-reference/environment-variables.md) for the full matrix.

## Workspace Locking (`workspace.lock`)

Mutating operations (`resource add/remove`, `checkpoint create/tag/delete/prune`, `gc`, `recovery execute`, `tx begin/compensate/commit/abort`, `policy set`, `doctor --heal`) are exclusive. An operating-system lock (`flock` on Linux/macOS, `LockFileEx` on Windows) is held on `workspace.lock` for the duration of the operation. The file itself stays in place; its JSON content only names the current holder (`pid`, `hostname`, `created_at`) for diagnostics.

### Contention Behavior

- The existence of `workspace.lock` means nothing; only the OS lock on it counts.
- If another process holds the lock, the competing invocation **fails fast with exit code `7` (`ERR_LOCKED`)** rather than blocking indefinitely or interleaving state mutations.
- Read-only queries (`status`, `resource list`, `checkpoint list/inspect/diff/verify`, `history`, `audit list/verify`, `recovery plan`) run without holding the exclusive write lock, taking advantage of SQLite WAL concurrent readers.
- There are no stale locks: the operating system releases the lock when its holder exits, even after `SIGKILL` or power loss. Never delete `workspace.lock`.
- Do not put `<storage>` on a network share whose file locks are not enforced across hosts.

## Startup Crash Detection & Reconciliation

The engine reads `<storage>/journal/*.json` for operations that did not reach `COMMITTED` or `ROLLED_BACK`. When such a journal exists:
- `ure status` flags the pending journal count and recommends `ure doctor --heal`.
- `ure doctor` inspects each incomplete journal and reports exact phase, pinned `pre_recovery_checkpoint_id`, and orphaned staging directories.
- `ure doctor --heal` executes deterministic reconciliation without blindly deleting safety baselines.

## Structured Error Taxonomy

Internal packages emit typed domain errors carrying:
- Machine-readable error code (`ERR_INTEGRITY`, `ERR_WORM_LOCKED`, `ERR_LOCKED`, etc.)
- Mapped canonical CLI exit code (`0..7`)
- Mapped HTTP status code for `ure serve` (`400`, `401`, `403`, `404`, `422`, `423`, `429`, `500`, `502`)
- Human-readable message scrubbed of secrets

## Graceful Shutdown & Signal Handling

Both `ure serve` and `ure mcp serve` listen for `SIGINT` and `SIGTERM`, propagating Go `context.Context` cancellation across:
- In-flight HTTP requests (graceful drain window).
- Active FastCDC chunk streaming (avoiding half-committed manifests; temp files cleaned up).
- SQLite WAL checkpoint/close and `workspace.lock` release on clean exit.
