# Compensating Transactions (Distributed Sagas)

When a multi-step workflow triggers external side effects (webhook registration, API state updates, lockfile creation, or remote SQL inserts), restoring a local checkpoint alone cannot undo those changes. URE implements **Saga compensating transactions** executed in **reverse (LIFO) order** upon `tx abort`.

## Supported Compensation Kinds (`v0.1.0`)

| Kind | Behavior on `tx abort` | Required Fields |
| --- | --- | --- |
| `http` | Sends HTTP request (default `POST`) with optional JSON payload to `--target` URL | `--name`, `--kind http`, `--target <url>`, optional `--method`, `--payload` |
| `file_delete` | Removes the given file (a missing file counts as done). Any path outside `<storage>` is accepted, also outside your resources, so review what registers it | `--name`, `--kind file_delete`, `--target <path>` |
| `sql` | Executes the SQL statement in `--payload` | `--name`, `--kind sql`, `--target sqlite:<path>` or `postgres://...`, `--payload "<SQL>"`; `ATTACH` is disabled for SQLite, and `<storage>` is off limits |

## Registering & Executing Compensations via CLI

```bash
# 1. Begin transaction (captures immutable baseline checkpoint)
ure tx begin --label "tenant-provision" --idempotency-key "prov-tenant-99-$(date +%s)"

# 2. Register ordered compensations as each forward step succeeds
ure tx compensate <tx_id> \
  --name "delete-dns-record" \
  --kind http \
  --target "http://127.0.0.1:9001/dns/rollback" \
  --method POST \
  --payload '{"tenant":"acme-99"}'

ure tx compensate <tx_id> \
  --name "remove-provisioning-marker" \
  --kind file_delete \
  --target "./data/provisioning-acme-99.lock"

# 3a. Forward workflow succeeded
ure tx commit <tx_id>

# 3b. Forward workflow failed -> executes remove-provisioning-marker THEN delete-dns-record,
#     and restores local resources to the baseline checkpoint
ure tx abort <tx_id> --approve
```

## HTTP REST v1 Equivalent

- `POST /v1/transactions`
- `POST /v1/transactions/{id}/compensations`
- `POST /v1/transactions/{id}/commit`
- `POST /v1/transactions/{id}/abort`
- `GET /v1/transactions`

## The Idempotency Rule (Critical!)

Network timeouts mean a compensation step might run **more than once** during retry or crash recovery. Every compensation handler **must** be idempotent:
- Deleting an already-deleted DNS record or marker file should return `200`/`204` (not a fatal error).
- HTTP compensation receivers should deduplicate using the transaction ID / `idempotency_key` carried in `--payload`.
- SQL compensations should target exact primary keys or state guards (`WHERE tx_id = ... AND state != 'reverted'`).

## Security Notice

1. **Never store raw credentials in `--payload`**: Use trusted internal loopback/service URLs where authentication is injected at the adapter/network layer, or scoped short-lived tokens.
2. **Audit Visibility**: Every `tx begin`, `tx compensate`, `tx commit`, and `tx abort` event is recorded in the hash-chained audit ledger (`ure audit list`), including the target of each compensation with secrets masked.
3. **Failure Honesty**: If an external compensation target is unreachable or returns `5xx`, URE records the failure explicitly rather than marking the Saga silently successful. The transaction stays open; run `ure tx abort` again once the target works. Steps that already succeeded are not repeated.
4. **Early Validation**: Invalid targets are rejected by `tx compensate`, not discovered during the abort. Policy (approval, rate limit) is checked before the first compensation runs.

## See Also

- [Distributed Recovery](distributed-recovery.md)
- [Transaction Recovery](transaction-recovery.md)
- [ADR-009 Sagas & Compensating Transactions](../13-design/architecture-decisions/ADR-009-sagas-and-compensating-transactions.md)
