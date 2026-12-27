"""Runs the SDK against a real `ure serve`, so a field name the server does not know cannot go unnoticed."""

from __future__ import annotations

import json
import os
import socket
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path

SDK_ROOT = Path(__file__).resolve().parents[1]
if str(SDK_ROOT) not in sys.path:
    sys.path.insert(0, str(SDK_ROOT))

from ure import (  # noqa: E402
    AgentGuard,
    HealthCheck,
    RecoveryEngine,
    UreError,
    UreHealthCheckError,
    UreIntegrityError,
    UreNotFoundError,
    UrePolicyError,
    UreValidationError,
)

BINARY = os.environ.get("URE_BINARY")


@unittest.skipUnless(BINARY, "URE_BINARY not set")
class LiveContractTest(unittest.TestCase):
    def setUp(self) -> None:
        tmp = tempfile.TemporaryDirectory(ignore_cleanup_errors=True)
        self.addCleanup(tmp.cleanup)
        self.tmp = Path(tmp.name)
        self.storage = self.tmp / ".ure"
        self.data = self.tmp / "data"
        self.data.mkdir()
        (self.data / "a.txt").write_text("v1", encoding="utf-8")
        (self.data / "skip.tmp").write_text("x", encoding="utf-8")

    def _serve(self) -> tuple[RecoveryEngine, str]:
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            url = f"127.0.0.1:{s.getsockname()[1]}"
        proc = subprocess.Popen(
            [str(BINARY), "--storage", str(self.storage), "serve", "--init", "--addr", url],
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        self.addCleanup(proc.wait)
        self.addCleanup(proc.kill)
        engine = RecoveryEngine(storage=str(self.storage), endpoint=f"http://{url}")
        for _ in range(100):
            try:
                engine.health_check()
                return engine, f"http://{url}"
            except UreError:
                time.sleep(0.05)
        self.fail("server did not start")

    def test_http_contract(self) -> None:
        out = subprocess.run(
            [str(BINARY), "--json", "keygen", "--out-dir", str(self.tmp / "keys")],
            capture_output=True, text=True, check=True,
        )
        keys = json.loads(out.stdout)
        engine, url = self._serve()
        engine.register_resource("d", "directory", str(self.data), exclude=["*.tmp"])
        chk = engine.checkpoint("v1", sign_key=keys["private_key"])
        self.assertTrue(chk.signed)
        self.assertEqual(chk.file_count, 1, "exclude was ignored")
        self.assertTrue(engine.verify(chk.id, pub_key=keys["public_key"]).valid)
        with self.assertRaises(UreIntegrityError):
            engine.verify(chk.id, pub_key=str(self.tmp / "none.pub"))

        target = self.data / "a.txt"
        target.write_text("v2", encoding="utf-8")
        probe = f"{url}/v1/healthz"
        with self.assertRaises(UreHealthCheckError):
            engine.recover(chk.id, health_checks=[HealthCheck("http", probe, 204, 2.0)], pub_key=keys["public_key"])
        self.assertEqual(target.read_text(encoding="utf-8"), "v2")
        engine.recover(
            chk.id,
            health_checks=[{"kind": "http", "target": probe, "timeout_seconds": 2}],
            pub_key=keys["public_key"],
        )
        self.assertEqual(target.read_text(encoding="utf-8"), "v1")

        tx = engine.begin_transaction("t")
        tx.add_compensation("hook", "http", probe, method="GET", payload={"id": 1})
        rec = tx.abort()
        self.assertEqual((rec.id, rec.status), (tx.id, "aborted"))

        with self.assertRaises(RuntimeError) as ctx, engine.transaction("bad") as bad:
            bad.add_compensation("down", "http", "http://127.0.0.1:1/")
            raise RuntimeError("boom")
        self.assertIsNotNone(bad.abort_error)
        if sys.version_info >= (3, 11):
            self.assertIn("abort failed", "".join(ctx.exception.__notes__))

    def _check_fixed_contract(self, engine: RecoveryEngine) -> None:
        engine.register_resource("d", "directory", str(self.data))
        target = self.data / "a.txt"
        chk = engine.checkpoint("v1")
        seen = engine.inspect(chk.id)
        self.assertEqual((seen.id, seen.file_count, seen.merkle_root), (chk.id, 2, chk.merkle_root))

        target.write_text("v2", encoding="utf-8")
        (self.data / "new.txt").write_text("n", encoding="utf-8")
        self.assertEqual(
            engine.plan_recovery(chk.id).actions,
            [{"action": "delete", "path": "new.txt"}, {"action": "restore", "path": "a.txt"}],
        )
        with self.assertRaises(UreHealthCheckError) as ctx:
            engine.recover(chk.id, health_checks=[HealthCheck("tcp", "127.0.0.1:1")])
        self.assertTrue(ctx.exception.details["report"]["rolled_back"])

        with self.assertRaises(UreValidationError):
            engine.delete_checkpoint(chk.id, yes=False)
        self.assertEqual(engine.inspect(chk.id).id, chk.id)
        with self.assertRaises(UreValidationError):
            engine.set_policy({"require_aproval": True})
        engine.set_policy(engine.get_policy())

        with self.assertRaises(RuntimeError), engine.transaction("t", idempotency_key="k"):
            raise RuntimeError("boom")
        with self.assertRaises(UreValidationError), engine.transaction("t", idempotency_key="k"):
            target.write_text("unprotected", encoding="utf-8")
        self.assertEqual(target.read_text(encoding="utf-8"), "v2")

        with self.assertRaises(UrePolicyError), AgentGuard(engine, label="g", deny_globs=["x.env"]):
            (self.data / "sub").mkdir()
            (self.data / "sub" / "x.env").write_text("s", encoding="utf-8")
        self.assertFalse((self.data / "sub" / "x.env").exists())

    def _check_new_routes(self, engine: RecoveryEngine) -> None:
        other = self.tmp / "other"
        other.mkdir()
        (other / "b.txt").write_text("b", encoding="utf-8")
        engine.register_resource("d", "directory", str(self.data))
        engine.register_resource("o", "directory", str(other))
        self.assertEqual(engine.checkpoint("one", resource_ids=["o"]).file_count, 1)
        with self.assertRaises(UreNotFoundError):
            engine.checkpoint("none", resource_ids=["missing"])

        self.assertEqual(engine.set_policy({"immutable_globs": ["zz/*"]})["immutable_globs"], ["zz/*"])
        self.assertFalse(engine.set_policy({"immutable_globs": []}).get("immutable_globs"))

        engine.set_policy({"retain_count": 1})
        engine.checkpoint("two")
        self.assertEqual(len(engine.prune(dry_run=True)["pruned"]), 1)
        self.assertEqual(len(engine.list_checkpoints()), 2)
        self.assertEqual(len(engine.prune()["pruned"]), 1)
        self.assertEqual(len(engine.list_checkpoints()), 1)
        self.assertTrue(engine.doctor()["healthy"])
        self.assertTrue(engine.doctor(heal=True)["healthy"])

    def _cli(self) -> RecoveryEngine:
        engine = RecoveryEngine(storage=str(self.storage), binary_path=BINARY)
        engine.initialize()
        return engine

    def test_fixed_contract_http(self) -> None:
        self._check_fixed_contract(self._serve()[0])

    def test_fixed_contract_cli(self) -> None:
        self._check_fixed_contract(self._cli())

    def test_new_routes_http(self) -> None:
        self._check_new_routes(self._serve()[0])

    def test_new_routes_cli(self) -> None:
        self._check_new_routes(self._cli())

    def test_cli_contract(self) -> None:
        engine = RecoveryEngine(storage=str(self.storage), binary_path=BINARY)
        engine.initialize()
        engine.register_resource("d", "directory", str(self.data))
        with self.assertRaises(UreValidationError):
            engine.recover("x", health_checks=[HealthCheck("http", "http://x", expected_status=204)])
        rep = engine.agent_guard([sys.executable, "-c", "raise SystemExit(3)"], label="exit-code")
        self.assertEqual(rep["command_exit_code"], 3)
        code = "import sys; open(sys.argv[1], 'w').close()"
        with self.assertRaises(UrePolicyError) as ctx:
            engine.agent_guard(
                [sys.executable, "-c", code, str(self.data / "a.key")], label="deny", deny_globs=["*.key"]
            )
        self.assertTrue(ctx.exception.details["reverted"])
        self.assertFalse((self.data / "a.key").exists())


if __name__ == "__main__":
    unittest.main()
