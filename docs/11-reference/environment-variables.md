# Environment Variables Reference

Environment variables override `<storage>/config.json` defaults and are overridden by explicit CLI flags. **Never commit secret environment variable values into source control.**

## Core Environment Variables

| Variable | Secret? | Default | Used By | Purpose |
| --- | --- | --- | --- | --- |
| `URE_STORAGE` | No | `./.ure` | All CLI commands, `ure serve`, `ure mcp serve`, SDKs | Fallback workspace storage directory when `--storage` is omitted |
| `URE_API_TOKEN` | **Yes** | Auto-generated `<storage>/api.token` (`0600`) | `ure serve`, SDK HTTP clients | Bearer token protecting all `/v1/*` routes except `GET /v1/healthz` |
| `URE_PASSPHRASE` | **Yes** | None | Encrypted workspaces (`--cipher != none`) | Passphrase fed into Argon2id KDF to derive 256-bit Envelope AEAD KEK |
| `URE_MASTER_KEY` | **Yes** | None | Encrypted workspaces | 256-bit KEK as 64 hex characters; wins over the file |
| `URE_MASTER_KEY_FILE` | **Yes** (path to secret) | None | Encrypted workspaces (`--cipher != none`) | File holding the KEK as 64 hex characters (`openssl rand -hex 32 > key`, mode `0600`) |
| `URE_POSTGRES_DSN` | **Yes** | None | Core engine | Keeps workspace metadata in PostgreSQL instead of `metadata.db` |
| `URE_S3_ENDPOINT`, `URE_S3_BUCKET` | No | None | Core engine | Store CAS objects in this S3-compatible bucket (both are needed) |
| `URE_S3_REGION`, `URE_S3_PREFIX` | No | None | Core engine | Region and key prefix |
| `URE_S3_ACCESS_KEY_ID`, `URE_S3_SECRET_ACCESS_KEY`, `URE_S3_SESSION_TOKEN` | **Yes** | None | Core engine | S3 credentials |
| `URE_S3_OBJECT_LOCK_MODE` | No | None | Core engine | `GOVERNANCE` or `COMPLIANCE`: apply Object Lock to stored objects |
| `URE_TRUSTED_PUBKEY` | No | None | Core engine | Ed25519 public key used to check signatures when no `--pub-key` is given; otherwise `<storage>/keys/ed25519.pub`. Keep the trusted key outside `<storage>` |
| `URE_BINARY` | No | search `bin/` and `PATH` | SDKs | Path of the `ure` binary in CLI mode |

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
$env:URE_API_TOKEN = (Get-Content "C:\secrets\ure_api_token.txt" -Raw).Trim()
$env:URE_PASSPHRASE = (Get-Content "C:\secrets\ure_passphrase.txt" -Raw).TrimEnd("`r", "`n")
```

## Security Notes

- Custom token env variable names can be specified with `ure serve --token-env <ENV_NAME>`.
- URE scrubs known sensitive variable values (`token`, `passphrase`, `dsn` passwords) from structured logs and audit exports.
- `ure agent guard` removes every `URE_*` variable from the environment of the command it runs. Other secrets in your environment are passed on; run untrusted agents in a container.
