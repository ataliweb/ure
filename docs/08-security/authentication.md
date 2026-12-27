# Authentication

URE enforces authentication proportional to each transport's trust boundary while keeping local developer workflows frictionless and secure by default.

## Authentication Across Interfaces

| Interface | Default Exposure | Authentication Mechanism |
| --- | --- | --- |
| **CLI (`ure ...`)** | Local OS user | OS filesystem DAC/ACL permissions on `<storage>` |
| **HTTP REST v1 (`ure serve`)** | `127.0.0.1:8420` (loopback only) | `Authorization: Bearer <token>` on every route **except** `GET /v1/healthz` |
| **MCP Server (`ure mcp serve`)** | `stdin` / `stdout` pipes | Host process spawn boundary (no network listener) |

## HTTP Bearer Token Authentication (`ure serve`)

### Auto-Generated Token (`<storage>/api.token`)

When starting `ure serve` without `URE_API_TOKEN` set, URE automatically generates a cryptographically random **256-bit hex token** and writes it to `<storage>/api.token` with strict `0600` permissions (owner read/write only).

### Explicit Token via Environment Variable (Recommended for Production)

```bash
export URE_API_TOKEN="$(openssl rand -hex 32)"
ure serve --addr 127.0.0.1:8420 --token-env URE_API_TOKEN
```

On Windows PowerShell:

```powershell
$bytes = New-Object byte[] 32
[System.Security.Cryptography.RandomNumberGenerator]::Fill($bytes)
$env:URE_API_TOKEN = [BitConverter]::ToString($bytes).Replace("-", "").ToLowerInvariant()
ure serve --addr 127.0.0.1:8420 --token-env URE_API_TOKEN
```

### Verification Details

- Tokens are compared using **constant-time comparison** (`crypto/subtle.ConstantTimeCompare`) to eliminate timing side-channels.
- Unauthenticated requests to any endpoint other than `GET /v1/healthz` return `401 Unauthorized` without revealing stack traces or storage paths.
- `GET /v1/healthz` returns solely `{"ok":true}` for container/orchestrator liveness probes—zero sensitive metadata exposed.

## Transport Encryption (TLS)

Binding `ure serve` to any non-loopback address (e.g., `0.0.0.0:8420` or a LAN IP) **must** enable TLS so Bearer tokens and payloads are never sent in plaintext:

```bash
ure serve \
  --addr 0.0.0.0:8420 \
  --token-env URE_API_TOKEN \
  --tls-cert /etc/ure/tls/server.crt \
  --tls-key /etc/ure/tls/server.key
```

Alternatively, bind strictly to `127.0.0.1:8420` behind a TLS/mTLS-terminating reverse proxy (Caddy, Nginx, Envoy).

## Token Rotation

1. Generate a new 256-bit token in your secret manager.
2. Update `URE_API_TOKEN` and gracefully restart `ure serve` (or delete `<storage>/api.token` to force regeneration on restart if using auto-generated mode).
3. Update clients/SDKs and verify `401` on the retired token.

## See Also

- [Authorization & Policy Controls](authorization.md)
- [API Reference](../11-reference/api-reference.md)
