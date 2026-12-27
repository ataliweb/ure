# SDK Error Handling

URE maps every failure consistently across CLI exit codes (`0..7`), HTTP REST v1 status codes, and SDK exceptions so automated callers can implement precise retry, alerting, or rollback logic without parsing fragile human-readable strings.

## Canonical Error Mapping Table

| Exit Code | Error Code | Typical HTTP Status | Retryable? | Recommended Application Action |
| --- | --- | --- | --- | --- |
| `0` | — | `200` / `201` | — | Operation succeeded |
| `1` | `ERR_INTERNAL`, `ERR_IO` | `500` | Maybe (after inspection) | Alert operator; check disk space, permissions, and `ure doctor` |
| `2` | `ERR_INVALID_INPUT`, `ERR_CONFIG` | `400` | No | Fix invalid flags, glob patterns, URLs, or `config.json` |
| `3` | `ERR_NOT_FOUND` | `404` | No | Verify checkpoint, resource, or transaction ID exists |
| `4` | `ERR_INTEGRITY`, `ERR_SIGNATURE`, `ERR_CRYPTO` | `422` | No | **Fail closed!** Halt deploy; verify KEK/passphrase, signing key, and run `ure checkpoint verify` |
| `5` | `ERR_POLICY`, `ERR_APPROVAL_REQUIRED`, `ERR_WORM_LOCKED` | `403` | No (needs policy change / approval) | Obtain approval (`--approve`), wait for WORM expiry, or review entropy/glob violation |
| `6` | `ERR_HEALTH_CHECK_FAILED` | `502` | Inspect before retry | Target was **auto-rolled back** to safety checkpoint; inspect failing app health logs |
| `7` | `ERR_LOCKED` | `423` | Yes (with jittered backoff) | Another mutating process holds `workspace.lock`; retry after brief delay |

## Handling Lock Contention (`7` / `ERR_LOCKED`)

Only exit code `7` (and transient transport timeouts against `ure serve`) is generally safe to retry automatically:

```python
import time
from ure import RecoveryEngine, UreError

def checkpoint_with_retry(engine: RecoveryEngine, label: str, attempts: int = 3):
    for attempt in range(1, attempts + 1):
        try:
            return engine.checkpoint(label=label)
        except UreError as exc:
            if exc.exit_code == 7 and attempt < attempts:
                time.sleep(0.25 * (2 ** attempt))
                continue
            raise
```

## When the Rollback of a Transaction Fails

`transaction()` / `withTransaction()` abort automatically when your code throws. If that abort fails too, your changes are still in place and the caller must know:

| SDK | What you get |
| --- | --- |
| Python | Your original exception, with a note (`URE transaction abort failed: ...`, Python 3.11+) and `tx.abort_error` set |
| TypeScript | `UreError` "could not be rolled back"; your error is its `cause` |
| PHP | `UreException` "could not be rolled back"; your exception is `getPrevious()` |

A failed abort can be retried with `ure tx abort <tx_id> --approve`; compensations that already ran are skipped.

## Handling Health-Probe Auto-Rollback (`6` / `ERR_HEALTH_CHECK_FAILED`)

Exit code `6` does **not** mean "half-broken." It means the target swap occurred, post-recovery probes failed, and URE executed automatic rollback back to the pinned `pre_recovery_checkpoint_id`. Your application should:

1. Emit a high-severity alert with the operation ID and failing probe target.
2. Check `ure history --limit 5` and `ure audit list --limit 10` to confirm `ROLLED_BACK`.
3. Do **not** blindly re-run recovery against the same checkpoint until the underlying application/config defect is diagnosed.

## Handling Cryptographic Failures (`4` / `ERR_INTEGRITY`, `ERR_SIGNATURE`, `ERR_CRYPTO`)

Never swallow or auto-bypass exit code `4`:
- Confirm `URE_PASSPHRASE` / `URE_MASTER_KEY_FILE` matches the key used at checkpoint creation (for AEAD decryption errors).
- Confirm `--pub-key` matches the signer key (for Ed25519 errors).
- Suspect bit-rot or active tampering if digest verification fails; restore from an off-host S3 replica or earlier verified checkpoint.

## Handling HTTP Authentication Failures (`401 Unauthorized`)

All endpoints except `GET /v1/healthz` require `Authorization: Bearer <token>`. When `ure serve` restarts without a fixed `URE_API_TOKEN`, verify the client reloads `<storage>/api.token` (or better, supply a stable token from your secret manager).
