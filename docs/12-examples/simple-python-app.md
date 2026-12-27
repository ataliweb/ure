# Example: Simple Python Application With Auto-Rollback

This complete example protects a Python application's configuration directory using `AsyncRecoveryEngine` and an automatic rollback transaction context manager.

## Scenario

An updater script writes new JSON settings and runs a validation step. If validation fails (or raises any exception), URE automatically rolls `./config` back to the pre-upgrade checkpoint and executes a registered cleanup compensation.

## Project Setup

```bash
mkdir -p py-ure-example/config
echo '{"mode":"stable","retries":3}' > py-ure-example/config/settings.json
cd py-ure-example
```

## Executable Script (`upgrade.py`)

```python
import asyncio
import json
import uuid
from pathlib import Path
from ure import AsyncRecoveryEngine


async def apply_bad_update(cfg_path: Path) -> None:
    data = json.loads(cfg_path.read_text(encoding="utf-8"))
    data["mode"] = "broken-v2"
    data["retries"] = -1  # Invalid!
    cfg_path.write_text(json.dumps(data, indent=2), encoding="utf-8")


def validate_config(cfg_path: Path) -> None:
    data = json.loads(cfg_path.read_text(encoding="utf-8"))
    if data.get("retries", 0) < 0:
        raise ValueError("Invalid negative retry count detected")


async def main() -> None:
    cfg_path = Path("./config/settings.json")
    async with AsyncRecoveryEngine(storage="./.ure") as engine:
        await engine.initialize(hash_algo="sha256", compression="zstd", retain_count=10)
        await engine.register_resource(
            resource_id="py-config",
            kind="directory",
            path="./config",
        )

        marker = Path("./config/.upgrade.lock")
        try:
            async with engine.transaction(
                label="settings-v2-upgrade",
                idempotency_key=f"py-cfg-v2-{uuid.uuid4()}",
            ) as tx:
                marker.write_text("upgrading", encoding="utf-8")
                await tx.add_compensation(
                    name="remove-upgrade-lock",
                    kind="file_delete",
                    target=str(marker),
                )

                await apply_bad_update(cfg_path)
                validate_config(cfg_path)  # Raises ValueError!
        except ValueError as exc:
            print(f"Upgrade aborted and rolled back: {exc}")

        print("Restored config:", cfg_path.read_text(encoding="utf-8"))
        print("Audit valid:", await engine.verify_audit())


if __name__ == "__main__":
    asyncio.run(main())
```

## Run & Verify

```bash
python3 upgrade.py
ure history --limit 5
ure audit verify
```

Expected outcome:
- `settings.json` returns cleanly to `{"mode":"stable","retries":3}`.
- `.upgrade.lock` is removed by the compensation step.
- `ure audit verify` exits `0`.
