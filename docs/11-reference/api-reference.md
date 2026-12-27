# HTTP REST v1 API Reference

The `ure serve` daemon exposes the URE v1 HTTP/JSON API on `127.0.0.1:8420` by default.

## Authentication & Common Headers

- **Unauthenticated endpoint**: `GET /v1/healthz` only (returns `{"ok":true}`).
- **All other endpoints**: Require `Authorization: Bearer <token>` verified using constant-time comparison against `URE_API_TOKEN` or `<storage>/api.token` (`0600`). Missing/invalid tokens return `401 Unauthorized`.
- **Content type**: `application/json` for all JSON request/response bodies.
- **Metrics format**: `GET /v1/metrics` returns Prometheus text exposition format (`text/plain; version=0.0.4`).

## Endpoint Summary (Exact v1 Contract)

| Method | Endpoint | Auth Required | Purpose |
| --- | --- | --- | --- |
| `GET` | `/v1/healthz` | No | Liveness probe (`{"ok":true}`) |
| `GET` | `/v1/status` | Yes | Workspace status, counts, lock state, pending journals |
| `GET` | `/v1/resources` | Yes | List registered resources |
| `POST` | `/v1/resources` | Yes | Register a new resource |
| `DELETE` | `/v1/resources/{id}` | Yes | Unregister a resource |
| `GET` | `/v1/checkpoints` | Yes | List checkpoints |
| `POST` | `/v1/checkpoints` | Yes | Create a new checkpoint |
| `GET` | `/v1/checkpoints/{id}` | Yes | Inspect checkpoint manifest & metadata |
| `DELETE` | `/v1/checkpoints/{id}` | Yes | Delete checkpoint (fails if WORM-locked / policy blocked) |
| `POST` | `/v1/checkpoints/{id}/verify` | Yes | Deep Merkle + optional Ed25519 verification |
| `GET` | `/v1/checkpoints/{id}/diff/{target}` | Yes | Structural & entropy diff (`target` = checkpoint ID or `working`) |
| `POST` | `/v1/gc` | Yes | Mark-and-sweep CAS garbage collection (supports dry-run flag) |
| `POST` | `/v1/checkpoints/prune` | Yes | Apply the retention policy. **Deletes unless `dry_run` is true** |
| `POST` | `/v1/doctor` | Yes | Inspect interrupted recoveries; `heal: true` resolves them. An unhealthy result is a normal answer with `healthy: false` |
| `GET` | `/v1/history` | Yes | Operation history log |
| `POST` | `/v1/recovery/plan` | Yes | Dry-run recovery plan & blast-radius report |
| `POST` | `/v1/recovery/execute` | Yes | Crash-safe WAIJ two-phase recovery |
| `POST` | `/v1/recovery/rehearsal` | Yes | Zero-touch isolated recovery rehearsal |
| `GET` | `/v1/transactions` | Yes | List Saga transactions |
| `POST` | `/v1/transactions` | Yes | Begin Saga transaction (captures baseline checkpoint) |
| `POST` | `/v1/transactions/{id}/compensations` | Yes | Register ordered compensation step |
| `POST` | `/v1/transactions/{id}/commit` | Yes | Commit Saga transaction |
| `POST` | `/v1/transactions/{id}/abort` | Yes | Abort transaction (restore baseline + reverse compensations) |
| `GET` | `/v1/policy` | Yes | Read active policy configuration |
| `PUT` | `/v1/policy` | Yes | Update policy configuration (audited) |
| `GET` | `/v1/audit` | Yes | List hash-chained audit ledger entries |
| `GET` | `/v1/audit/verify` | Yes | Recompute & verify entire SHA-256 audit chain |
| `GET` | `/v1/metrics` | Yes | Prometheus exposition metrics |

## Request Fields

Bodies are decoded strictly: an unknown field is answered with `400`, never ignored.

| Endpoint | Fields |
| --- | --- |
| `POST /v1/resources` | `id`, `kind`, `path`, `excludes`, `dsn` |
| `POST /v1/checkpoints` | `label`, `parent_id`, `tags`, `sign_key_path`, `worm_hours`, `resource_ids` (default: all; an unknown ID is `404`) |
| `POST /v1/checkpoints/{id}/verify` | `pub_key_path` |
| `POST /v1/gc`, `POST /v1/checkpoints/prune` | `dry_run` |
| `POST /v1/doctor` | `heal` |
| `GET /v1/audit/verify` | query `expect_head`: fails if the ledger no longer contains this hash |
| `POST /v1/recovery/execute` | `checkpoint_id`, `approve`, `skip_safety`, `pub_key_path`, `health_checks` |
| `POST /v1/recovery/rehearsal` | `checkpoint_id`, `keep_sandbox`, `pub_key_path`, `health_checks` |
| `POST /v1/transactions` | `label`, `idempotency_key` |
| `POST /v1/transactions/{id}/compensations` | `name`, `kind`, `target`, `method`, `payload` (a string; JSON must be encoded) |
| `POST /v1/transactions/{id}/abort` | `approve` |
| `PUT /v1/policy` | Any [policy field](configuration-reference.md); fields you leave out keep their value |

An entry of `health_checks` has `kind` (`http`, `tcp`, `sqlite`, `file_hash`), `target`, and optionally `timeout_ms` (default 5000), `expected_status` (http; default any 2xx) and `expected`. Key paths are paths on the server.

## Representative Requests & Responses

### Health Check

```bash
curl -s http://127.0.0.1:8420/v1/healthz
```

```json
{"ok":true}
```

### Register Resource (`POST /v1/resources`)

```bash
curl -s -X POST http://127.0.0.1:8420/v1/resources \
  -H "Authorization: Bearer ${URE_API_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{
    "id": "app-config",
    "kind": "directory",
    "path": "./config",
    "excludes": ["*.tmp"]
  }'
```

### Create Checkpoint (`POST /v1/checkpoints`)

```bash
curl -s -X POST http://127.0.0.1:8420/v1/checkpoints \
  -H "Authorization: Bearer ${URE_API_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{
    "label": "pre-deploy-2.0",
    "tags": {"env": "prod"},
    "worm_hours": 24
  }'
```

### Plan / Rehearse / Execute Recovery

```bash
# Plan
curl -s -X POST http://127.0.0.1:8420/v1/recovery/plan \
  -H "Authorization: Bearer ${URE_API_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"checkpoint_id":"<id>"}'

# Rehearse
curl -s -X POST http://127.0.0.1:8420/v1/recovery/rehearsal \
  -H "Authorization: Bearer ${URE_API_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"checkpoint_id":"<id>"}'

# Execute with approval & health probe
curl -s -X POST http://127.0.0.1:8420/v1/recovery/execute \
  -H "Authorization: Bearer ${URE_API_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{
    "checkpoint_id": "<id>",
    "approve": true,
    "health_checks": [
      {"kind": "http", "target": "http://127.0.0.1:8080/health", "expected_status": 200, "timeout_ms": 3000}
    ]
  }'
```

### Begin & Abort Saga Transaction

```bash
curl -s -X POST http://127.0.0.1:8420/v1/transactions \
  -H "Authorization: Bearer ${URE_API_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"label":"migration-042","idempotency_key":"mig-042"}'

curl -s -X POST http://127.0.0.1:8420/v1/transactions/<tx_id>/compensations \
  -H "Authorization: Bearer ${URE_API_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "undo-webhook",
    "kind": "http",
    "target": "http://127.0.0.1:9000/undo",
    "method": "POST",
    "payload": "{\"tx\":\"mig-042\"}"
  }'

curl -s -X POST http://127.0.0.1:8420/v1/transactions/<tx_id>/abort \
  -H "Authorization: Bearer ${URE_API_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"approve": true}'
```

## Error Mapping

Errors return JSON envelopes containing the structured `ERR_*` code (see [Error Codes](error-codes.md)):

| HTTP Status | Typical URE Code |
| --- | --- |
| `400 Bad Request` | `ERR_INVALID_INPUT`, `ERR_CONFIG` |
| `401 Unauthorized` | Missing or invalid Bearer token |
| `403 Forbidden` | `ERR_POLICY`, `ERR_APPROVAL_REQUIRED`, `ERR_WORM_LOCKED` |
| `404 Not Found` | `ERR_NOT_FOUND` |
| `422 Unprocessable Entity` | `ERR_INTEGRITY`, `ERR_SIGNATURE`, `ERR_CRYPTO` |
| `423 Locked` | `ERR_LOCKED` |
| `429 Too Many Requests` | Rate limit of the daemon |
| `500 Internal Server Error` | `ERR_INTERNAL`, `ERR_IO` |
| `502 Bad Gateway` | `ERR_HEALTH_CHECK_FAILED` (live state was rolled back) |

Where a report exists (verify, rehearsal, execute, abort), its fields are in the same JSON object next to `error`.
