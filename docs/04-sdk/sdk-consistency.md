# SDK Consistency Contract

All four URE SDKs (Go, Python, TypeScript/Node.js, PHP) implement the same semantic guarantees defined by the **URE v1 Protocol Contract**. When developing or reviewing an SDK change, verify every invariant below.

## 1. Separation of Checkpoints and Transactions

- **Checkpoints** are immutable point-in-time sealed snapshots. You never call `commit(checkpoint)`.
- **Transactions** (`begin_transaction` / `beginTransaction`) are mutable Saga scopes anchored to an immutable baseline checkpoint (`checkpoint_id`), carrying ordered compensations and terminating strictly in `commit()` or `abort()`.

## 2. Explicit Resource Registration

SDKs must never automatically register `"."` or `cwd` on initialization. Every resource must be registered explicitly via `register_resource` / `registerResource` with a unique `id`, valid `kind` (`file`, `directory`, `sqlite`, `postgres`, `custom`), and explicit `path` (plus optional `exclude` and `dsn`).

## 3. Dual-Mode Parity

Methods supported in CLI-IPC mode must also work identically over HTTP REST v1 (`ure serve`), except commands that inherently require local binary invocation (such as workspace `init` or `keygen`, which operators run once via CLI).

## 4. Exact Error & Exit Code Fidelity

| Exit Code | Canonical Code | SDK Semantics |
| --- | --- | --- |
| `0` | Success | Return typed result |
| `1` | `ERR_INTERNAL`, `ERR_IO` | Raise operational/IO error |
| `2` | `ERR_INVALID_INPUT`, `ERR_CONFIG` | Raise validation/config error |
| `3` | `ERR_NOT_FOUND` | Raise not-found error |
| `4` | `ERR_INTEGRITY`, `ERR_SIGNATURE`, `ERR_CRYPTO` | Raise integrity/crypto error |
| `5` | `ERR_POLICY`, `ERR_APPROVAL_REQUIRED`, `ERR_WORM_LOCKED` | Raise policy/approval/WORM error |
| `6` | `ERR_HEALTH_CHECK_FAILED` | Raise health-check-failed error (noting auto-rollback ran) |
| `7` | `ERR_LOCKED` | Raise concurrency lock contention error |

## 5. Subprocess Safety (CLI-IPC Mode)

- Always pass arguments as structured `argv` arrays (`execFile` / `subprocess.run(..., shell=False)` / `proc_open($cmdArray)`), **never** shell-interpolated command strings.
- Always append `--json` and parse strictly from `stdout`; read diagnostics only from `stderr`.
- No default timeout: killing the engine in the middle of a recovery is worse than waiting. Callers may set one.
- Options the CLI cannot express must raise a validation error, never be dropped.

## 6. Secret Hygiene

- Never log `Authorization: Bearer <token>` headers, `URE_PASSPHRASE`, or PostgreSQL DSN credentials inside exception messages or debug output.
- Never embed secrets inside checkpoint `label` or `tags` values.
