# CLI Reference (`ure`)

Complete canonical command and flag reference matching the **URE v1 Contract** (`0.1.0`).

## Global Flags (Accepted Anywhere in Arguments)

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--storage <dir>` | — | `./.ure` (fallback `URE_STORAGE`) | Storage workspace directory |
| `--json` | — | `false` | Emit valid JSON exclusively to `stdout` |
| `--quiet` | `-q` | `false` | Suppress non-essential human-readable output |
| `--verbose` | `-v` | `false` | Emit diagnostic logs to `stderr` |

## Complete Command Grammar

```text
ure init [--storage <dir>] [--hash sha256|blake2b-256] [--cipher none|aes-256-gcm|xchacha20-poly1305] [--compression zstd|none] [--retain-count <int>] [--symlink-policy deny|preserve] [--postgres-dsn <dsn>]
ure status
ure keygen [--out-dir <dir>]
ure resource add --id <id> --kind <file|directory|sqlite|postgres|custom> --path <path> [--exclude <glob>...] [--dsn <dsn>]
ure resource remove <id>
ure resource list
ure checkpoint create [--label <label>] [--resource <id>...] [--tag <k=v>...] [--parent <id>] [--sign-key <path>] [--worm-hours <int>]
ure checkpoint list
ure checkpoint inspect <id>
ure checkpoint diff <base-id> [target-id|working]
ure checkpoint verify <id> [--pub-key <path>]
ure checkpoint tag <id> <k=v>...
ure checkpoint delete <id> [--yes]
ure checkpoint prune [--dry-run] [--yes]
ure gc [--dry-run]
ure history [--limit <n>]
ure recovery plan <id>
ure recovery execute <id> [--approve] [--skip-safety] [--pub-key <path>] [--health-http <url>] [--health-tcp <host:port>] [--health-sqlite <path>]
ure recovery rehearsal <id> [--keep-sandbox] [--pub-key <path>] [--health-http <url>] [--health-sqlite <path>]
ure tx begin --label <label> [--idempotency-key <key>]
ure tx compensate <tx-id> --name <step> --kind <http|file_delete|sql> --target <url_or_path> [--method POST] [--payload <json>]
ure tx commit <tx-id>
ure tx abort <tx-id> [--approve]
ure tx list
ure policy show
ure policy set [--require-approval=true|false] [--max-recoveries-per-hour <n>] [--retain-count <n>] [--retain-max-age-hours <n>] [--require-signed=true|false] [--max-entropy-delta <float>] [--immutable-glob <glob>... | --clear-immutable-globs]
ure agent guard --label <label> [--deny-glob <glob>...] [--max-deleted <n>] [--max-entropy-delta <float>] [--auto-revert=true|false] -- <cmd> [args...]
ure audit list [--limit <n>]
ure audit verify [--expect-head <hash>]
ure audit export [--out <file>]
ure doctor [--heal]
ure serve [--init] [--addr 127.0.0.1:8420] [--token-env URE_API_TOKEN] [--tls-cert <path> --tls-key <path>]
ure mcp serve [--allow-approve]
ure version
```

## Command Summary Table

| Command | Mutates Workspace? | Acquires `workspace.lock`? | Notes |
| --- | --- | --- | --- |
| `init` | Yes | Creates workspace | Repeating it with the same settings is harmless; different hash, cipher or compression is refused |
| `status` | No | No | Shows counts, config summary, pending journals |
| `keygen` | Yes (`keys/`) | No / directory write | Writes `ed25519.key` (`0600`) and `ed25519.pub`; refuses to overwrite existing keys |
| `resource add/remove` | Yes | Yes | Explicit resource registry |
| `resource list` | No | No | Masks DSN secrets |
| `checkpoint create/tag/delete` | Yes | Yes | Respects WORM lock (`exit 5`) on delete |
| `checkpoint list/inspect/diff/verify` | No | No | Read-only WAL queries & chunk verification |
| `checkpoint prune` | Yes (unless `--dry-run`) | Yes | Applies the retention policy; needs `--yes`; never touches WORM-locked checkpoints or ones in use |
| `gc` | Yes (unless `--dry-run`) | Yes (when sweeping) | Preserves active checkpoints & journal baselines |
| `history` | No | No | Recent recovery/mutation log |
| `recovery plan` | No | No | Dry run: diff, policy decision, size estimate |
| `recovery execute` | Yes (+ live targets) | Yes | Full 12-state WAIJ orchestrator |
| `recovery rehearsal` | No (live targets) | Sandbox only | Empirical RTO & integrity proof |
| `tx begin/compensate/commit/abort` | Yes | Yes | Distributed Saga lifecycle |
| `tx list` | No | No | Lists open/committed/aborted transactions |
| `policy show` | No | No | Displays active Policy-as-Code rules |
| `policy set` | Yes | Yes | Audited policy update |
| `agent guard` | Yes | Yes (pre/post) | Wraps child cmd; enforces blast-radius & entropy |
| `audit list/verify/export` | No | No | Read/verify/export hash-chained audit ledger |
| `doctor [--heal]` | Only with `--heal` | Yes with `--heal` | Reconciles interrupted journals; exits `1` if something stays unresolved |
| `serve` | Serves API | Per mutating req | Default `127.0.0.1:8420`, Bearer auth; `--init` creates a missing workspace, encrypted with `aes-256-gcm` if `URE_PASSPHRASE` or a master key is set and unencrypted otherwise |
| `mcp serve` | Serves stdio MCP | Per mutating tool | 11 JSON-RPC 2.0 tools on `stdin`/`stdout`; approval by the agent only with `--allow-approve` |
| `version` | No | No | Prints version & build info |

## Exit Codes (`0..7`)

See [Error Codes](error-codes.md) for full details: `0` success, `1` operational/IO, `2` usage/config, `3` not found, `4` integrity/signature/crypto, `5` policy/approval/WORM/blast-radius, `6` health check failed & rolled back, `7` lock contention.
