# Python SDK (`sdks/python/`)

The URE Python SDK targets **Python 3.10+** with **zero mandatory third-party runtime dependencies**. It exposes both synchronous (`RecoveryEngine`) and asynchronous (`AsyncRecoveryEngine`) clients with idiomatic context managers (`with` / `async with`) and strict separation between **immutable checkpoints** and **scoped Saga transactions**.

## Installation

Install directly from the repository path:

```bash
pip install -e ./sdks/python
```

Ensure the `ure` static binary is on `PATH` (for CLI-IPC mode), or start `ure serve` (for HTTP REST v1 mode).

## Synchronous Quickstart (`RecoveryEngine`)

```python
from ure import RecoveryEngine

with RecoveryEngine(storage="./.ure", binary_path="/usr/local/bin/ure") as engine:
    engine.initialize(hash_algo="sha256", compression="zstd", retain_count=20)
    engine.register_resource(
        resource_id="app-config",
        kind="directory",
        path="./config",
        exclude=["*.tmp"],
    )

    chk = engine.checkpoint(label="before-config-edit", tags={"env": "staging"})
    verification = engine.verify(chk.id)
    if not verification.valid:
        raise RuntimeError(f"Integrity verification failed for {chk.id}")

    plan = engine.plan_recovery(chk.id)
    print(f"Planned files to restore: {plan}")
```

## Asynchronous Transaction Context Manager (`AsyncRecoveryEngine`)

Use `async with engine.transaction(...)` for atomic upgrade workflows. Exiting cleanly commits the transaction; raising any exception automatically invokes `tx.abort()`, executing two-phase recovery back to the transaction's baseline checkpoint and running registered compensations in reverse order.

```python
import asyncio
import uuid
from ure import AsyncRecoveryEngine


async def apply_v2_upgrade() -> None:
    # Replace with real migration / config update logic
    with open("./config/version.txt", "w", encoding="utf-8") as handle:
        handle.write("2.0.0\n")


async def run_safe_upgrade() -> None:
    async with AsyncRecoveryEngine(storage="./.ure") as engine:
        await engine.initialize()
        await engine.register_resource(
            resource_id="app-config",
            kind="directory",
            path="./config",
        )

        async with engine.transaction(
            label="before-v2-upgrade",
            idempotency_key=f"upgrade-v2-{uuid.uuid4()}",
        ) as tx:
            await tx.add_compensation(
                name="notify-rollback",
                kind="http",
                target="http://127.0.0.1:9000/hooks/rollback",
                method="POST",
                payload={"tx_id": tx.id},
            )
            await apply_v2_upgrade()

            report = await engine.verify(tx.checkpoint_id)
            if not report.valid:
                raise RuntimeError("Checkpoint integrity verification failed")


if __name__ == "__main__":
    asyncio.run(run_safe_upgrade())
```

## HTTP REST v1 Transport Mode

Connect to a running `ure serve` daemon using `endpoint` and `api_token` (never hardcode production tokens; read from `URE_API_TOKEN` or `<storage>/api.token`):

```python
import os
from ure import RecoveryEngine

with RecoveryEngine(
    endpoint="http://127.0.0.1:8420",
    api_token=os.environ["URE_API_TOKEN"],
) as engine:
    status = engine.health_check()
    checkpoints = engine.list_checkpoints()
    audit_ok = engine.verify_audit()
    print(status, len(checkpoints), audit_ok)
```

## Recovery With Post-Swap Health Probes

```python
from ure import HealthCheck

result = engine.recover(
    checkpoint_id=chk.id,
    approve=True,
    health_checks=[
        HealthCheck("http", "http://127.0.0.1:8080/health"),
        HealthCheck("tcp", "127.0.0.1:8080"),
        HealthCheck("sqlite", "./data/app.db"),
    ],
)
```

`expected_status` and `timeout_seconds` of a `HealthCheck` need the HTTP transport; in CLI mode they raise `UreValidationError`.

If any mandatory probe fails, the engine rolls back automatically to the pinned `pre_recovery_checkpoint_id` and raises the Python exception mapped to exit code `6` (`ERR_HEALTH_CHECK_FAILED`).

## Rehearsal & Drift Checking

```python
rehearsal = engine.rehearsal(checkpoint_id=chk.id)
diff = engine.diff(base_id=chk.id, target_id="working")
```

## Testing the Python SDK

```bash
python3 -m unittest discover -s sdks/python/tests -v
```

See also: [Error Handling](error-handling.md) and [Simple Python App Example](../12-examples/simple-python-app.md).
