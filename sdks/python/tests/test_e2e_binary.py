"""Live end-to-end integration tests for the Python SDK against the compiled `ure` binary."""

from __future__ import annotations

import os
import shutil
import sys
import tempfile
import unittest
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[3]
SDK_ROOT = Path(__file__).resolve().parents[1]
if str(SDK_ROOT) not in sys.path:
    sys.path.insert(0, str(SDK_ROOT))

from ure import RecoveryEngine, UreNotFoundError  # noqa: E402


def _find_ure_binary() -> str | None:
    env_bin = os.environ.get("URE_BINARY")
    if env_bin and Path(env_bin).is_file():
        return env_bin
    for rel in (Path("bin") / "ure.exe", Path("bin") / "ure"):
        candidate = REPO_ROOT / rel
        if candidate.is_file():
            return str(candidate)
    for name in ("ure.exe", "ure"):
        found = shutil.which(name)
        if found:
            return found
    return None


URE_BINARY = _find_ure_binary()


@unittest.skipUnless(URE_BINARY is not None, "Compiled ure binary not present (skipping live E2E test)")
class TestPythonSdkLiveBinary(unittest.TestCase):
    def test_checkpoint_diff_verify_rehearsal_and_tx_rollback(self) -> None:
        assert URE_BINARY is not None
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            storage = root / ".ure"
            data_dir = root / "config"
            data_dir.mkdir(parents=True)
            cfg_file = data_dir / "app.json"
            original = '{"version": 1, "mode": "safe"}\n'
            cfg_file.write_text(original, encoding="utf-8")

            with RecoveryEngine(storage=storage, binary_path=URE_BINARY) as engine:
                self.assertEqual(engine.mode, "cli")
                engine.initialize(retain_count=10)
                status = engine.status()
                self.assertIsInstance(status, dict)

                reg = engine.register_resource("app-config", "directory", str(data_dir))
                self.assertEqual(reg.id, "app-config")
                self.assertTrue(any(r.id == "app-config" for r in engine.list_resources()))

                base = engine.checkpoint("baseline", tags={"suite": "python-e2e"})
                self.assertTrue(base.id)

                # Mutate target and confirm diff detects it
                cfg_file.write_text('{"version": 2, "mode": "canary"}\n', encoding="utf-8")
                diff = engine.diff(base.id, "working")
                self.assertTrue(diff.modified or diff.added or diff.deleted)

                # Verify baseline integrity & execute isolated rehearsal
                ver = engine.verify(base.id)
                self.assertTrue(ver.valid)

                reh = engine.rehearsal(base.id)
                self.assertTrue(reh.passed)

                # Transaction rollback must restore state to tx baseline
                before_tx = cfg_file.read_text(encoding="utf-8")
                with self.assertRaises(RuntimeError):
                    with engine.transaction("broken-upgrade"):
                        cfg_file.write_text("CORRUPTED_BYTES\x00\xff", encoding="utf-8")
                        raise RuntimeError("Simulated migration crash")
                self.assertEqual(cfg_file.read_text(encoding="utf-8"), before_tx)

                # Explicit recovery back to original v1 baseline
                rec = engine.recover(base.id, approve=True)
                self.assertTrue(rec.checkpoint_id or rec.status)
                self.assertEqual(cfg_file.read_text(encoding="utf-8"), original)

                # Dry-run GC & tamper-evident audit ledger verification
                engine.gc(dry_run=True)
                audit = engine.verify_audit()
                self.assertTrue(audit.valid)

                # Missing checkpoint should raise typed UreNotFoundError (exit code 3)
                with self.assertRaises(UreNotFoundError):
                    engine.inspect("chk-does-not-exist-99999")


if __name__ == "__main__":
    unittest.main()
