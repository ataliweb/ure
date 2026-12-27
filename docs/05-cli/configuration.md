# CLI Configuration

The `ure` CLI resolves workspace settings from `<storage>/config.json`, environment variables, and command-line flags.

## Precedence Hierarchy

1. **CLI flags** (highest precedence)
2. **Environment variables** (`URE_STORAGE`, `URE_API_TOKEN`, `URE_PASSPHRASE`, `URE_MASTER_KEY_FILE`, etc.)
3. **`<storage>/config.json`**
4. **Built-in safe defaults**

## Inspecting Active Settings

```bash
ure status --json
ure policy show --json
```

## Core `config.json` Fields

| Field | Allowed Values | Default | Description |
| --- | --- | --- | --- |
| `hash` | `sha256`, `blake2b-256` | `sha256` | Content-addressing & Merkle digest algorithm |
| `cipher` | `none`, `aes-256-gcm`, `xchacha20-poly1305` | `none` | Envelope AEAD cipher for CAS objects |
| `compression` | `zstd`, `none` | `zstd` | Streaming chunk compression algorithm |
| `retain_count` | integer `>= 0` | configured at `init` | Minimum checkpoint count retained by policy |
| `policy` | object | safe defaults | Approval gate, rate limit, signing requirement, entropy delta, immutable globs |

For the complete field-by-field schema, see [`docs/11-reference/configuration-reference.md`](../11-reference/configuration-reference.md).

## Changing Settings Safely

- **Policy fields** are updated cleanly through `ure policy set ...`, which validates inputs, updates `metadata.db` / `config.json`, and appends a hash-chained audit record.
- **Cryptographic settings (`hash`, `cipher`)**: Changing the workspace cipher or hash algorithm after chunks exist does **not** automatically re-encrypt or re-hash existing objects. Initialize a fresh workspace and capture new checkpoints if migrating algorithms.

## Multi-Workspace Usage

Target distinct projects or environments explicitly without changing directories:

```bash
export URE_STORAGE=/srv/ure/billing
ure status

# Override temporarily per command
ure --storage /srv/ure/auth status --json
```
