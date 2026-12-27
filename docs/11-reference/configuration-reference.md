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
| `hash` | string | `"sha256"`, `"blake2b-256"` | `"sha256"` | Digest algorithm for FastCDC chunks and Merkle manifests |
| `cipher` | string | `"none"`, `"aes-256-gcm"`, `"xchacha20-poly1305"` | `"none"` | Envelope AEAD cipher for CAS objects |
| `compression` | string | `"zstd"`, `"none"` | `"zstd"` | Chunk compression prior to optional encryption |
| `retain_count` | integer | `>= 0` | initialized default | Minimum checkpoints kept by retention policy |
| `policy` | object | See Policy Fields below | safe defaults | Active Policy-as-Code rules |

## Policy Fields (Managed via `ure policy set` / `PUT /v1/policy`)

| CLI Flag | Field | Type | Description |
| --- | --- | --- | --- |
| `--require-approval=true\|false` | `require_approval` | boolean | Require `--approve` / `"approve": true` for recovery execution & tx abort |
| `--max-recoveries-per-hour <n>` | `max_recoveries_per_hour` | integer | Rolling hourly rate cap preventing rollback loops |
| `--retain-count <n>` | `retain_count` | integer | Retention count floor |
| `--retain-max-age-hours <n>` | `retain_max_age_hours` | integer | Maximum target retention age in hours |
| `--require-signed=true\|false` | `require_signed` | boolean | Reject recovery from unsigned or invalidly signed manifests |
| `--max-entropy-delta <float>` | `max_entropy_delta` | float | Maximum permitted Shannon entropy increase (`ΔH`, bits/byte) |
| `--immutable-glob <glob>...` | `immutable_globs` | string array | Protected path glob patterns blocking unauthorized modification |

## Example `config.json`

```json
{
  "version": "1",
  "hash": "sha256",
  "cipher": "aes-256-gcm",
  "compression": "zstd",
  "retain_count": 30,
  "policy": {
    "require_approval": true,
    "max_recoveries_per_hour": 5,
    "retain_count": 30,
    "retain_max_age_hours": 720,
    "require_signed": true,
    "max_entropy_delta": 1.5,
    "immutable_globs": [
      "secrets/**",
      "*.pem"
    ]
  }
}
```

## Editing Guidelines

- Use `ure policy set` or `PUT /v1/policy` to mutate policy fields so validation runs and an audit ledger record is appended.
- Do **not** store secrets (`URE_PASSPHRASE`, `URE_API_TOKEN`, private keys) inside `config.json`.
- Do **not** mutate `hash` or `cipher` in-place after sealed checkpoints exist in `<storage>/objects/`; create a new workspace instead.
