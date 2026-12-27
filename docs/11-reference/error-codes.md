# Error Codes & Exit Codes Reference

URE enforces one deterministic error taxonomy across the CLI (`0..7`), HTTP REST v1 API, MCP tool responses, and all polyglot SDKs.

## Canonical Exit Code Table (`0..7`)

| Exit Code | Structured Error Code(s) | Typical HTTP Status | Meaning | Fail-Closed Behavior / Action |
| --- | --- | --- | --- | --- |
| `0` | — | `200` / `201` | Success | Proceed normally |
| `1` | `ERR_INTERNAL`, `ERR_IO` | `500` | General operational, filesystem, or I/O error | Check disk space, permissions, OS file locks, and run `ure doctor` |
| `2` | `ERR_INVALID_INPUT`, `ERR_CONFIG` | `400` | Invalid CLI usage, malformed flag/glob/URL, or invalid `config.json` | Fix command arguments or configuration |
| `3` | `ERR_NOT_FOUND` | `404` | Resource, checkpoint, or transaction ID does not exist | Confirm ID with `resource list`, `checkpoint list`, or `tx list` |
| `4` | `ERR_INTEGRITY`, `ERR_SIGNATURE`, `ERR_CRYPTO` | `422` / `400` | Digest mismatch, missing/corrupt CAS chunk, bad Ed25519 signature, wrong AEAD key/AAD | **Do not bypass.** Verify KEK/pub-key; suspect bit-rot or tampering |
| `5` | `ERR_POLICY`, `ERR_APPROVAL_REQUIRED`, `ERR_WORM_LOCKED` | `403` / `423` | Policy gate blocked operation, `--approve` missing, WORM lock active, recovery rate limit hit, or `agent guard` blast-radius/entropy breach | Obtain explicit approval, wait for WORM expiry, or review violating diff |
| `6` | `ERR_HEALTH_CHECK_FAILED` | `500` / `409` | Post-recovery health probe failed; **automatic rollback executed** to safety checkpoint | Inspect failing service/DB probe logs and `ure history` |
| `7` | `ERR_LOCKED` | `409` / `423` | Concurrency lock contention on `<storage>/workspace.lock` | Retry with jittered backoff or inspect dead PID via `ure doctor` |

## Detailed Error Code Breakdown

| Code | Common Triggers |
| --- | --- |
| `ERR_INTERNAL` | Unexpected invariant violation or database error |
| `ERR_IO` | Permission denied, `ENOSPC` disk full, cross-device failure, Windows sharing violation |
| `ERR_INVALID_INPUT` | Missing required flag (`--id`, `--kind`, `--path`), bad URL/port, empty label |
| `ERR_CONFIG` | Unparseable `config.json`, unsupported `--hash`/`--cipher`/`--compression` |
| `ERR_NOT_FOUND` | Unknown checkpoint ID, resource ID, or transaction ID |
| `ERR_INTEGRITY` | Merkle root mismatch, corrupted/truncated CAS chunk, missing chunk file, path traversal in manifest |
| `ERR_SIGNATURE` | Detached `.sig` missing when `--require-signed=true` or Ed25519 verification fails |
| `ERR_CRYPTO` | Missing/wrong `URE_PASSPHRASE` / `URE_MASTER_KEY_FILE`, AEAD tag failure, AAD mismatch |
| `ERR_POLICY` | Exceeded `max_recoveries_per_hour`, touched `immutable_glob`, `agent guard` deleted count / deny-glob / entropy delta exceeded |
| `ERR_APPROVAL_REQUIRED` | `require_approval=true` and `--approve` / `"approve": true` omitted |
| `ERR_WORM_LOCKED` | Attempted delete on checkpoint where `now < worm_until` |
| `ERR_HEALTH_CHECK_FAILED` | `--health-http`, `--health-tcp`, or `--health-sqlite` failed after swap; reverted cleanly |
| `ERR_LOCKED` | Active writer holds `<storage>/workspace.lock` |

## See Also

- [SDK Error Handling](../04-sdk/error-handling.md)
- [Troubleshooting](../09-operations/troubleshooting.md)
