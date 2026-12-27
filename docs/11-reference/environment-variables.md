# Environment Variables Reference

Environment variables override `<storage>/config.json` defaults and are overridden by explicit CLI flags. **Never commit secret environment variable values into source control.**

## Core Environment Variables

| Variable | Secret? | Default | Used By | Purpose |
| --- | --- | --- | --- | --- |
| `URE_STORAGE` | No | `./.ure` | All CLI commands, `ure serve`, `ure mcp serve`, SDKs | Fallback workspace storage directory when `--storage` is omitted |
| `URE_API_TOKEN` | **Yes** | Auto-generated `<storage>/api.token` (`0600`) | `ure serve`, SDK HTTP clients | Bearer token protecting all `/v1/*` routes except `GET /v1/healthz` |
| `URE_PASSPHRASE` | **Yes** | None | Encrypted workspaces (`--cipher != none`) | Passphrase fed into Argon2id KDF to derive 256-bit Envelope AEAD KEK |
| `URE_MASTER_KEY_FILE` | **Yes** (path to secret) | None | Encrypted workspaces (`--cipher != none`) | Path to external key material file (`0600`) used for Envelope AEAD KEK |
| `URE_PG_DSN` | **Yes** | None | Operator shell scripts | Conventional variable for passing PostgreSQL DSN to `--dsn "${URE_PG_DSN}"` |
| `URE_LOG_LEVEL` | No | `info` | Core engine diagnostics (optional) | Logging verbosity (`debug`, `info`, `warn`, `error`) when supported; `--verbose` enables debug |

## Platform-Specific Variable Assignment

### Linux / macOS (`bash` / `zsh`)

```bash
export URE_STORAGE="/var/lib/ure/workspace"
export URE_API_TOKEN="$(cat /run/secrets/ure_api_token)"
export URE_PASSPHRASE="$(cat /run/secrets/ure_passphrase)"
```

### Windows (PowerShell)

```powershell
$env:URE_STORAGE = "C:\srv\ure\workspace"
$env:URE_API_TOKEN = Get-Content "C:\secrets\ure_api_token.txt" -Raw
$env:URE_PASSPHRASE = Get-Content "C:\secrets\ure_passphrase.txt" -Raw
```

## Security Notes

- Custom token env variable names can be specified with `ure serve --token-env <ENV_NAME>`.
- URE scrubs known sensitive variable values (`token`, `passphrase`, `dsn` passwords) from structured logs and audit exports.
- Remember that child processes spawned by `ure agent guard` may inspect inherited environment variables on the same host unless cleared! **Unset `URE_PASSPHRASE` and `URE_API_TOKEN` before running untrusted agent commands** (or isolate the agent inside a container with a minimal environment).
