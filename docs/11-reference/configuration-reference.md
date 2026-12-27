# Configuration Reference (`config.json`)

Workspace settings live at `<storage>/config.json` (default `./.ure/config.json`).

## Resolution Precedence

1. CLI flags (`--storage`, `--hash`, `--cipher`, `--compression`, etc.)
2. Environment variables (`URE_STORAGE`, `URE_API_TOKEN`, `URE_PASSPHRASE`, `URE_MASTER_KEY_FILE`)
3. `<storage>/config.json`
4. Safe built-in defaults

## Workspace Configuration Fields

| Field | Type | Allowed Values | Default | Notes |
| --- | --- | --- | --- | --- |
| `hash_algo` | string | `"sha256"`, `"blake2b-256"` | `"sha256"` | Digest algorithm for FastCDC chunks and Merkle manifests |
| `cipher` | string | `"none"`, `"aes-256-gcm"`, `"xchacha20-poly1305"` | `"none"`; `"aes-256-gcm"` if a key is set at `init` | Envelope AEAD cipher for CAS objects |
| `compression` | string | `"zstd"`, `"none"` | `"zstd"` | Chunk compression prior to optional encryption |
| `retain_count` | integer | `>= 0` | initialized default | Initial value of the policy's `retain_count` |
| `kdf_salt_hex` | string | hex | generated | Argon2id salt. **Needed to decrypt**: back it up with the workspace |
| `key_check` | string | hex | generated | Sealed test value; a wrong key is refused when the workspace is opened |
| `symlink_policy` | string | `"deny"`, `"preserve"` | `"deny"` | How symlinks in resources are treated |
| `postgres_dsn` | string | DSN | — | Metadata in PostgreSQL; prefer `URE_POSTGRES_DSN` |
| `s3` | object | `endpoint`, `region`, `bucket`, `prefix`, `force_path_style`, `object_lock_mode`, `object_lock_retain_hours` | — | CAS objects in an S3-compatible bucket; pass credentials as `URE_S3_*` |

Running `ure init` again with the same `hash`, `cipher` and `compression` changes nothing; with different ones it is refused.

## Policy Fields (Stored in the Metadata Database, Managed via `ure policy set` / `PUT /v1/policy`)

| CLI Flag | Field | Type | Description |
| --- | --- | --- | --- |
| `--require-approval=true\|false` | `require_approval` | boolean | Require `--approve` / `"approve": true` for recovery execution & tx abort |
| `--max-recoveries-per-hour <n>` | `max_recoveries_per_hour` | integer | Rolling hourly rate cap preventing rollback loops |
| `--retain-count <n>` | `retain_count` | integer | The newest `n` checkpoints are never pruned; `0` disables pruning |
| `--retain-max-age-hours <n>` | `retain_max_age_hours` | integer | Older checkpoints beyond the count are pruned after this age; `0` = regardless of age |
| `--require-signed=true\|false` | `require_signed` | boolean | Reject recovery from unsigned or invalidly signed manifests |
| `--max-entropy-delta <float>` | `max_entropy_delta` | float | Maximum permitted Shannon entropy increase (`ΔH`, bits/byte) |
| `--immutable-glob <glob>...` | `immutable_globs` | string array | Recovery needs `--approve` to change a matching file; `agent guard` reports any change. `--clear-immutable-globs` empties the list |

## Example `config.json`

```json
{
  "schema_version": 1,
  "version": "0.1.0",
  "hash_algo": "sha256",
  "cipher": "aes-256-gcm",
  "compression": "zstd",
  "retain_count": 30,
  "symlink_policy": "deny",
  "kdf_salt_hex": "<generated>",
  "created_at": "2026-12-27T00:00:00Z"
}
```

## Editing Guidelines

- Use `ure policy set` or `PUT /v1/policy` to mutate policy fields so validation runs and an audit ledger record is appended.
- Do **not** store secrets (`URE_PASSPHRASE`, `URE_API_TOKEN`, private keys) inside `config.json`.
- Do **not** mutate `hash_algo` or `cipher` in-place after sealed checkpoints exist in `<storage>/objects/`; create a new workspace instead.
