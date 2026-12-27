#!/usr/bin/env python3
"""Real-world URE Python SDK demo: safe application upgrade with automatic rollback.

Run from the repository root:
    py examples/python_safe_upgrade/demo.py
"""

from __future__ import annotations

import json
import os
import sys
import tempfile
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(REPO_ROOT / "sdks" / "python"))

from ure import RecoveryEngine, resolve_binary_path  # noqa: E402


def main() -> None:
    binary = os.environ.get("URE_BINARY") or resolve_binary_path()
    with tempfile.TemporaryDirectory(prefix="ure-py-demo-") as tmp:
        root = Path(tmp)
        storage = root / ".ure"
        config_dir = root / "app_config"
        config_dir.mkdir(parents=True)
        settings_path = config_dir / "settings.json"

        v1_config = {"version": "1.4.2", "feature_flags": {"payments": True}, "pool_size": 16}
        settings_path.write_text(json.dumps(v1_config, indent=2) + "\n", encoding="utf-8")

        with RecoveryEngine(storage=storage, binary_path=binary) as engine:
            print(f"[1/6] Initializing URE workspace ({storage}) via {binary}")
            engine.initialize(retain_count=20)

            print("[2/6] Registering protected configuration directory")
            engine.register_resource("app-config", "directory", str(config_dir))

            print("[3/6] Capturing immutable pre-upgrade baseline checkpoint")
            baseline = engine.checkpoint(
                label="pre-v2-upgrade",
                tags={"env": "production", "release": "1.4.2"},
            )
            print(f"      Checkpoint ID: {baseline.id} (merkle={baseline.merkle_root[:24]}...)")

            print("[4/6] Executing simulated corrupted upgrade inside engine.transaction()")
            try:
                with engine.transaction("upgrade-to-v2") as tx:
                    settings_path.write_text("{CORRUPTED JSON PAYLOAD!!!\n", encoding="utf-8")
                    # Simulate validation catching malformed config
                    json.loads(settings_path.read_text(encoding="utf-8"))
            except json.JSONDecodeError as exc:
                print(f"      Upgrade failed ({exc.msg}); URE automatically rolled back tx={tx.tx_id}")

            restored = json.loads(settings_path.read_text(encoding="utf-8"))
            assert restored == v1_config, f"Expected v1 config after rollback, got: {restored}"
            print(f"      Verified restored version: {restored['version']}")

            print("[5/6] Verifying baseline checkpoint cryptographic integrity")
            verification = engine.verify(baseline.id)
            assert verification.valid, f"Integrity check failed: {verification.errors}"
            print(f"      Integrity valid={verification.valid} chunks={verification.checked_chunks}")

            print("[6/6] Verifying hash-chained tamper-evident audit ledger")
            audit = engine.verify_audit()
            assert audit.valid, f"Audit ledger check failed: {audit.errors}"
            print(f"      Audit valid={audit.valid} entries={audit.entry_count}")

        print("SUCCESS: All upgrade safety checks passed.")


if __name__ == "__main__":
    main()
