# Universal Recovery Engine (URE) — Python SDK

Zero-dependency Python 3.10+ SDK for **Universal Recovery Engine (URE)** supporting both:

- **Direct CLI JSON-IPC mode** (default when `endpoint=None`) — invokes the compiled `ure` binary with `--storage <dir> --json`.
- **HTTP REST v1 Daemon mode** (when `endpoint="http://127.0.0.1:8420"` is supplied) — authenticates via `Authorization: Bearer <token>` from `api_token`, `URE_API_TOKEN`, or `<storage>/api.token`.

Both synchronous (`RecoveryEngine`) and asynchronous (`AsyncRecoveryEngine`) APIs provide full parity.

## Installation

From source (no third-party runtime dependencies required):

```bash
pip install ./sdks/python
```

Or run directly with `PYTHONPATH=sdks/python`.

## Quick Start (Async Transaction Guard)

```python
import asyncio
from ure import AsyncRecoveryEngine


async def run_safe_upgrade() -> None:
    async with AsyncRecoveryEngine(storage="./.ure") as engine:
        await engine.initialize()
        await engine.register_resource(
            resource_id="app-config",
            kind="directory",
            path="./config",
        )

        async with engine.transaction(label="before-v2-upgrade") as tx:
            # Apply your risky mutation here
            report = await engine.verify(tx.checkpoint_id)
            if not report.valid:
                raise RuntimeError("Checkpoint integrity verification failed")
            # Clean exit commits the transaction; any exception aborts & rolls back.


if __name__ == "__main__":
    asyncio.run(run_safe_upgrade())
```

## AI Agent Guard Decorator

```python
from ure import RecoveryEngine
from ure.agent import recoverable_task

engine = RecoveryEngine(storage="./.ure")

@recoverable_task(engine, label="agent-edit-config")
def rewrite_config() -> None:
    ...
```

## Running Tests

```bash
python -m unittest discover -s sdks/python/tests -v
```

`test_sdk_protocol.py` tests every SDK operation and error code mapping against an in-process REST v1 mock server. `test_e2e_binary.py` runs real live end-to-end tests whenever `URE_BINARY` or `./bin/ure(.exe)` is present.
