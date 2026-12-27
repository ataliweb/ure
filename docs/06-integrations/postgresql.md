# PostgreSQL Integration

URE supports registering PostgreSQL databases via `--kind postgres` and `--dsn <dsn>` for point-in-time logical snapshot capture, checkpoint verification, and schema-coupled migration recovery.

## Registering a PostgreSQL Resource

```bash
# Prefer supplying DSNs via environment expansion in scripts rather than hardcoding secrets
ure resource add \
  --id main-postgres \
  --kind postgres \
  --path ./backups/pg-main \
  --dsn "${URE_PG_DSN}"
```

> **Security Notice**: Always use a least-privilege database role scoped to the target database, enable TLS (`sslmode=verify-full` in production), and avoid committing DSN strings with passwords into Git or checkpoint labels. URE redacts DSN credentials in structured logs and audit exports.

## Honest Scope & Production Readiness (`v0.1.0`)

As noted in [`ROADMAP.md`](../../ROADMAP.md) and [`docs/01-overview/limitations.md`](../01-overview/limitations.md):
- PostgreSQL support in `v0.1.0` targets **repeatable logical snapshot workflows** (schema + table state at migration boundaries), **not** continuous physical WAL archiving / PITR for multi-terabyte OLTP clusters.
- Always test live backup, rehearsal, and restore against a **staging clone** of your exact PostgreSQL major version (14–17) before relying on it for production migrations.
- For very large production clusters, combine URE's application/config/Saga checkpoints with specialized physical backup tools (`pgBackRest`, `Barman`, or cloud RDS/AlloyDB PITR).

## Recommended Migration Pattern

```bash
# 1. Capture pre-migration checkpoint covering both app config & DB logical state
ure checkpoint create --label "pre-migration-042" --tag db=main-postgres --worm-hours 24

# 2. Verify checkpoint integrity before running DDL
ure checkpoint verify <checkpoint_id>

# 3. Run migration inside a Saga transaction with post-check health probes
ure tx begin --label "migration-042" --idempotency-key "pg-mig-042"
# ... execute migration ...
# On success:
ure tx commit <tx_id>
# On failure:
ure tx abort <tx_id> --approve
```

## Pairing With Post-Recovery Health Probes

Because PostgreSQL runs as a network service, combine recovery with application-level HTTP and TCP checks:

```bash
ure recovery execute <checkpoint_id> \
  --approve \
  --health-tcp 127.0.0.1:5432 \
  --health-http http://127.0.0.1:8080/readyz
```

## See Also

- [Database Migration Example](../12-examples/database-migration.md)
- [Non-Goals](../01-overview/non-goals.md)
- [Roadmap](../../ROADMAP.md)
