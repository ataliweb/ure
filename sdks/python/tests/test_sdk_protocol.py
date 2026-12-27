"""Protocol tests for the URE Python SDK against an in-process REST v1 mock server."""

from __future__ import annotations

import json
import os
import shutil
import socket
import sys
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from types import SimpleNamespace
from typing import Any
from unittest.mock import patch

SDK_ROOT = Path(__file__).resolve().parents[1]
if str(SDK_ROOT) not in sys.path:
    sys.path.insert(0, str(SDK_ROOT))

from ure import (  # noqa: E402
    AgentGuard,
    AsyncAgentGuard,
    AsyncRecoveryEngine,
    CliTransport,
    HealthCheck,
    RecoveryEngine,
    UreError,
    UreHealthCheckError,
    UreIntegrityError,
    UreLockError,
    UreNotFoundError,
    UrePolicyError,
    UreValidationError,
    recoverable_task,
)
from ure.agent import _matches_glob  # noqa: E402
from ure.errors import error_for_exit_code  # noqa: E402
from ure.models import AuditVerification  # noqa: E402
from ure.transport import resolve_binary_path  # noqa: E402


class MockState:
    def __init__(self, token: str) -> None:
        self.token = token
        self.requests: list[tuple[str, str, str | None, Any]] = []
        self.resources: dict[str, dict[str, Any]] = {}
        self.checkpoints: dict[str, dict[str, Any]] = {}
        self.transactions: dict[str, dict[str, Any]] = {}
        self.compensations: dict[str, list[dict[str, Any]]] = {}
        self.policy: dict[str, Any] = {"retain_count": 10, "require_approval": False}
        self.forced_error: tuple[int, dict[str, Any]] | None = None
        self.chk_seq = 0
        self.tx_seq = 0
        self.diff_override: dict[str, Any] | None = None


def make_handler(state: MockState) -> type[BaseHTTPRequestHandler]:
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, format: str, *args: Any) -> None:  # noqa: A002
            return

        def _send(self, status: int, body: dict[str, Any]) -> None:
            raw = json.dumps(body).encode("utf-8")
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)

        def _read_body(self) -> dict[str, Any]:
            length = int(self.headers.get("Content-Length") or "0")
            if length == 0:
                return {}
            return json.loads(self.rfile.read(length).decode("utf-8"))

        def _dispatch(self, method: str) -> None:
            path_only = self.path.split("?", 1)[0]
            auth_header = self.headers.get("Authorization")
            body = self._read_body() if method in ("POST", "PUT") else None
            state.requests.append((method, self.path, auth_header, body))

            if path_only == "/v1/healthz" and method == "GET":
                self._send(200, {"ok": True})
                return

            if auth_header != f"Bearer {state.token}":
                self._send(
                    401,
                    {"error": {"code": "ERR_POLICY", "message": "Unauthorized", "exit_code": 5}},
                )
                return

            if state.forced_error is not None:
                status, err_body = state.forced_error
                state.forced_error = None
                self._send(status, err_body)
                return

            if path_only == "/v1/status" and method == "GET":
                self._send(200, {"ok": True, "version": "0.1.0", "mode": "daemon"})
                return

            if path_only == "/v1/resources":
                if method == "GET":
                    self._send(200, {"resources": list(state.resources.values())})
                    return
                if method == "POST":
                    assert body is not None
                    rid = body["id"]
                    state.resources[rid] = dict(body)
                    self._send(201, state.resources[rid])
                    return

            if path_only.startswith("/v1/resources/") and method == "DELETE":
                rid = path_only.removeprefix("/v1/resources/")
                if rid not in state.resources:
                    self._send(404, {"error": "resource not found", "code": "ERR_NOT_FOUND"})
                    return
                del state.resources[rid]
                self._send(200, {"deleted": rid})
                return

            if path_only == "/v1/checkpoints":
                if method == "GET":
                    self._send(200, {"checkpoints": list(state.checkpoints.values())})
                    return
                if method == "POST":
                    assert body is not None
                    state.chk_seq += 1
                    cid = f"chk-{state.chk_seq:04d}"
                    rec = {
                        "id": cid,
                        "label": body.get("label", ""),
                        "tags": body.get("tags", {}),
                        "parent_id": body.get("parent_id"),
                        "merkle_root": f"sha256:{state.chk_seq:064x}",
                        "file_count": 3,
                        "total_bytes": 1024,
                        "signed": bool(body.get("sign_key")),
                    }
                    state.checkpoints[cid] = rec
                    self._send(201, rec)
                    return

            if path_only == "/v1/checkpoints/prune" and method == "POST":
                assert body is not None
                self._send(200, {"dry_run": body["dry_run"], "kept": 1, "pruned": [], "protected": {}})
                return

            if path_only == "/v1/doctor" and method == "POST":
                assert body is not None
                self._send(200, {"healthy": False, "healed": body["heal"], "findings": []})
                return

            if path_only.startswith("/v1/checkpoints/"):
                rest = path_only.removeprefix("/v1/checkpoints/")
                parts = rest.split("/")
                cid = parts[0]
                if len(parts) == 1:
                    if method == "GET":
                        if cid not in state.checkpoints:
                            self._send(404, {"error": "not found", "exit_code": 3})
                            return
                        self._send(200, {"record": state.checkpoints[cid], "manifest": {"files": []}})
                        return
                    if method == "DELETE":
                        if cid not in state.checkpoints:
                            self._send(404, {"error": "not found", "exit_code": 3})
                            return
                        del state.checkpoints[cid]
                        self._send(200, {"deleted": cid})
                        return
                if len(parts) == 2 and parts[1] == "verify" and method == "POST":
                    self._send(
                        200,
                        {
                            "valid": True,
                            "checkpoint_id": cid,
                            "checked_chunks": 5,
                            "signature_valid": True,
                        },
                    )
                    return
                if len(parts) == 3 and parts[1] == "diff" and method == "GET":
                    if state.diff_override is not None:
                        self._send(200, state.diff_override)
                        return
                    self._send(
                        200,
                        {
                            "base_id": cid,
                            "target_id": parts[2],
                            "added": ["new.txt"],
                            "modified": ["app.conf"],
                            "deleted": [],
                            "entropy_delta": 0.12,
                        },
                    )
                    return

            if path_only == "/v1/gc" and method == "POST":
                assert body is not None
                self._send(200, {"dry_run": body.get("dry_run", False), "reclaimed_bytes": 512})
                return

            if path_only == "/v1/history" and method == "GET":
                self._send(200, {"history": [{"op": "checkpoint", "id": "chk-0001"}]})
                return

            if path_only == "/v1/recovery/plan" and method == "POST":
                assert body is not None
                self._send(
                    200,
                    {
                        "checkpoint_id": body["checkpoint_id"],
                        "requires_approval": True,
                        "policy_allowed": False,
                        "policy_reason": "approval required",
                        "diff": {
                            "added": [{"rel_path": "new.txt"}],
                            "modified": [{"rel_path": "app.conf"}],
                            "deleted": [],
                            "entropy_delta": 0.5,
                            "immutable_violations": ["app.conf"],
                        },
                    },
                )
                return

            if path_only == "/v1/recovery/execute" and method == "POST":
                assert body is not None
                self._send(
                    200,
                    {
                        "status": "COMMITTED",
                        "operation_id": "op-0001",
                        "checkpoint_id": body["checkpoint_id"],
                        "safety_checkpoint_id": "chk-safety",
                        "rolled_back": False,
                    },
                )
                return

            if path_only == "/v1/recovery/rehearsal" and method == "POST":
                assert body is not None
                self._send(
                    200,
                    {
                        "passed": True,
                        "checkpoint_id": body["checkpoint_id"],
                        "rto_ms": 14.5,
                        "sandbox_path": "/tmp/sandbox-1" if body.get("keep_sandbox") else None,
                    },
                )
                return

            if path_only == "/v1/transactions":
                if method == "GET":
                    self._send(200, {"transactions": list(state.transactions.values())})
                    return
                if method == "POST":
                    assert body is not None
                    key = body.get("idempotency_key")
                    for old in state.transactions.values():
                        if key and old["idempotency_key"] == key:
                            self._send(201, old)
                            return
                    state.tx_seq += 1
                    tid = f"tx-{state.tx_seq:04d}"
                    rec = {
                        "id": tid,
                        "label": body.get("label", ""),
                        "checkpoint_id": f"chk-tx-{state.tx_seq:04d}",
                        "status": "OPEN",
                        "idempotency_key": body.get("idempotency_key"),
                    }
                    state.transactions[tid] = rec
                    state.compensations[tid] = []
                    self._send(201, rec)
                    return

            if path_only.startswith("/v1/transactions/"):
                rest = path_only.removeprefix("/v1/transactions/")
                parts = rest.split("/")
                tid = parts[0]
                if len(parts) == 2 and parts[1] == "compensations" and method == "POST":
                    assert body is not None
                    state.compensations.setdefault(tid, []).append(body)
                    self._send(201, {"tx_id": tid, "compensation": body})
                    return
                if len(parts) == 2 and parts[1] == "commit" and method == "POST":
                    state.transactions[tid]["status"] = "COMMITTED"
                    self._send(200, state.transactions[tid])
                    return
                if len(parts) == 2 and parts[1] == "abort" and method == "POST":
                    state.transactions[tid]["status"] = "ABORTED"
                    self._send(200, state.transactions[tid])
                    return

            if path_only == "/v1/policy":
                if method == "GET":
                    self._send(200, state.policy)
                    return
                if method == "PUT":
                    assert body is not None
                    state.policy.update(body)
                    self._send(200, state.policy)
                    return

            if path_only == "/v1/audit" and method == "GET":
                self._send(200, {"entries": [{"seq": 1, "action": "init"}]})
                return

            if path_only == "/v1/audit/verify" and method == "GET":
                self._send(200, {"valid": True, "entry_count": 7})
                return

            self._send(404, {"error": f"unhandled route: {method} {path_only}"})

        def do_GET(self) -> None:  # noqa: N802
            self._dispatch("GET")

        def do_POST(self) -> None:  # noqa: N802
            self._dispatch("POST")

        def do_PUT(self) -> None:  # noqa: N802
            self._dispatch("PUT")

        def do_DELETE(self) -> None:  # noqa: N802
            self._dispatch("DELETE")

    return Handler


class TestPythonSdkProtocol(unittest.TestCase):
    def setUp(self) -> None:
        self.tmpdir = tempfile.TemporaryDirectory()
        self.storage = Path(self.tmpdir.name) / ".ure"
        self.storage.mkdir(parents=True)
        self.token = "tok_test_secret_1234567890"
        (self.storage / "api.token").write_text(f"{self.token}\n", encoding="utf-8")

        self.state = MockState(self.token)
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), make_handler(self.state))
        host, port = self.server.server_address
        self.endpoint = f"http://{host}:{port}"
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def tearDown(self) -> None:
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=3)
        self.tmpdir.cleanup()

    def test_sync_full_lifecycle_reads_api_token_file(self) -> None:
        with patch.dict(os.environ, {}, clear=False):
            os.environ.pop("URE_API_TOKEN", None)
            with RecoveryEngine(storage=self.storage, endpoint=self.endpoint) as engine:
                self.assertEqual(engine.mode, "http")

                health = engine.health_check()
                self.assertTrue(health["ok"])
                # /v1/healthz must NOT send Authorization header
                self.assertIsNone(self.state.requests[0][2])

                init = engine.initialize()
                self.assertEqual(init["version"], "0.1.0")
                self.assertEqual(self.state.requests[1][2], f"Bearer {self.token}")

                res = engine.register_resource("cfg", "directory", "./config", exclude=["*.tmp"])
                self.assertEqual(res.id, "cfg")
                self.assertEqual(len(engine.list_resources()), 1)

                chk = engine.checkpoint("baseline", tags={"env": "staging"}, worm_hours=24)
                self.assertEqual(chk.id, "chk-0001")
                self.assertEqual(chk.tags["env"], "staging")
                self.assertEqual(engine.inspect(chk.id).label, "baseline")
                self.assertEqual(len(engine.list_checkpoints()), 1)

                diff = engine.diff(chk.id, "working")
                self.assertEqual(diff.modified, ["app.conf"])
                self.assertAlmostEqual(diff.entropy_delta, 0.12)

                ver = engine.verify(chk.id)
                self.assertTrue(ver.valid)
                self.assertTrue(ver.signature_valid)

                plan = engine.plan_recovery(chk.id)
                self.assertTrue(plan.requires_approval)
                self.assertEqual((plan.policy_allowed, plan.policy_reason), (False, "approval required"))
                self.assertEqual(
                    plan.actions,
                    [{"action": "delete", "path": "new.txt"}, {"action": "restore", "path": "app.conf"}],
                )
                self.assertEqual((plan.conflicts, plan.entropy_delta), (["app.conf"], 0.5))

                rec = engine.recover(
                    chk.id,
                    approve=True,
                    health_checks=[HealthCheck(kind="http", target="http://127.0.0.1:9999/health")],
                )
                self.assertEqual(rec.status, "COMMITTED")
                self.assertFalse(rec.rolled_back)

                reh = engine.rehearsal(chk.id, keep_sandbox=True)
                self.assertTrue(reh.passed)
                self.assertEqual(reh.sandbox_path, "/tmp/sandbox-1")

                self.assertEqual(engine.gc(dry_run=True)["reclaimed_bytes"], 512)
                self.assertEqual(len(engine.history(limit=5)), 1)
                self.assertEqual(engine.set_policy({"retain_count": 30})["retain_count"], 30)
                self.assertEqual(engine.get_policy()["retain_count"], 30)
                self.assertEqual(len(engine.list_audit(limit=10)), 1)
                self.assertTrue(engine.verify_audit().valid)

                engine.delete_checkpoint(chk.id)
                self.assertEqual(len(engine.list_checkpoints()), 0)
                engine.unregister_resource("cfg")
                self.assertEqual(len(engine.list_resources()), 0)

    def test_sync_transaction_commit_and_auto_abort(self) -> None:
        with RecoveryEngine(
            storage=self.storage, endpoint=self.endpoint, api_token=self.token
        ) as engine:
            with engine.transaction("deploy-ok", idempotency_key="idem-1") as tx:
                tx.add_compensation(
                    "revert-webhook",
                    "http",
                    "http://127.0.0.1:9000/undo",
                    payload={"id": 42},
                )
            self.assertEqual(self.state.transactions[tx.tx_id]["status"], "COMMITTED")
            self.assertEqual(len(self.state.compensations[tx.tx_id]), 1)

            with self.assertRaises(RuntimeError):
                with engine.transaction("deploy-fail") as tx2:
                    raise RuntimeError("boom")
            self.assertEqual(self.state.transactions[tx2.tx_id]["status"], "ABORTED")
            self.assertEqual(len(engine.list_transactions()), 2)

    def test_agent_guard_and_decorator_sync(self) -> None:
        with RecoveryEngine(
            storage=self.storage, endpoint=self.endpoint, api_token=self.token
        ) as engine:
            @recoverable_task(engine, label="safe-edit", deny_globs=["secrets/*"])
            def good_task(x: int) -> int:
                return x * 2

            self.assertEqual(good_task(21), 42)
            self.assertEqual(self.state.transactions["tx-0001"]["status"], "COMMITTED")

            self.state.diff_override = {
                "base_id": "chk-tx-0002",
                "target_id": "working",
                "added": [],
                "modified": ["secrets/prod.env"],
                "deleted": [],
                "entropy_delta": 0.1,
            }
            with self.assertRaises(UrePolicyError):
                with AgentGuard(engine, label="bad-edit", deny_globs=["secrets/*"]) as guard:
                    pass
            self.assertTrue(guard.reverted)
            self.assertEqual(self.state.transactions["tx-0002"]["status"], "ABORTED")
            self.state.diff_override = None

    def _engine(self) -> RecoveryEngine:
        return RecoveryEngine(storage=self.storage, endpoint=self.endpoint, api_token=self.token)

    def test_finished_transaction_is_not_reused(self) -> None:
        engine = self._engine()
        with self.assertRaises(RuntimeError), engine.transaction("t", idempotency_key="k"):
            raise RuntimeError("boom")
        ran = False
        with self.assertRaises(UreValidationError):
            with engine.transaction("t", idempotency_key="k"):
                ran = True
        self.assertFalse(ran)

    def test_guard_follows_engine_rules(self) -> None:
        for path, pattern, expected in [
            ("sub/x.env", "x.env", True),
            ("sub/.env", ".env*", True),
            ("a.txt", "**/a.txt", True),
            ("x/y/a.txt", "**/a.txt", True),
            ("secrets/a/b", "secrets/**", True),
            ("secrets/a/b", "secrets/*", False),
            ("src/node_modules/p/i.js", "**/node_modules/**", True),
            ("k1.pem", "k[0-9].pem", True),
            ("kx.pem", "k[^0-9].pem", True),
            ("k1.pem", "k[^0-9].pem", False),
            ("a+b.txt", "a+?.txt", True),
            ("notes.txt", "", False),
        ]:
            self.assertEqual(_matches_glob(path, pattern), expected, (path, pattern))

        engine = self._engine()
        for extra in ({"max_file_entropy_delta": 7.7}, {"immutable_violations": ["a"]}):
            self.state.diff_override = {"modified": [{"rel_path": "a"}], "entropy_delta": 0.1, **extra}
            with self.assertRaises(UrePolicyError):
                with AgentGuard(engine, label="g", max_entropy_delta=1.0) as guard:
                    pass
            self.assertTrue(guard.reverted)

    def test_guard_reverts_when_the_check_fails(self) -> None:
        engine = self._engine()
        with patch.object(engine, "diff", side_effect=UreError("diff failed")):
            with self.assertRaisesRegex(UreError, "diff failed"):
                with AgentGuard(engine, label="g") as guard:
                    pass
        self.assertTrue(guard.reverted)
        self.assertEqual(self.state.transactions["tx-0001"]["status"], "ABORTED")

    def test_http_error_keeps_the_report(self) -> None:
        self.state.forced_error = (
            502,
            {
                "report": {"op_id": "rec-1", "rolled_back": True},
                "error": {"code": "ERR_HEALTH_CHECK_FAILED", "message": "down", "exit_code": 6},
            },
        )
        with self.assertRaises(UreHealthCheckError) as ctx:
            self._engine().recover("chk-1")
        self.assertTrue(ctx.exception.details["report"]["rolled_back"])

        broken = {"valid": False, "entries": 5, "broken_seq": 3, "failure_desc": "hash mismatch"}
        self.state.forced_error = (422, broken)
        with self.assertRaisesRegex(UreIntegrityError, "^hash mismatch$") as audit:
            self._engine().verify_audit()
        rep = AuditVerification.from_dict(audit.exception.details)
        self.assertEqual((rep.broken_at, rep.errors), (3, ["hash mismatch"]))

    def test_lost_connection_is_a_ure_error(self) -> None:
        with socket.create_server(("127.0.0.1", 0)) as srv:
            url = f"http://127.0.0.1:{srv.getsockname()[1]}"

            def drop_first() -> None:
                conn, _ = srv.accept()
                conn.recv(65536)
                conn.close()

            thread = threading.Thread(target=drop_first)
            thread.start()
            engine = RecoveryEngine(storage=self.storage, endpoint=url, timeout=0.5)
            with self.assertRaisesRegex(UreError, "failed"):
                engine.status()
            thread.join()
            with self.assertRaisesRegex(UreError, "timed out"):
                engine.status()

    def test_delete_requires_yes_and_new_routes(self) -> None:
        engine = self._engine()
        with self.assertRaises(UreValidationError):
            engine.delete_checkpoint("chk-1", yes=False)
        self.assertEqual(self.state.requests, [])
        self.assertTrue(engine.prune(dry_run=True)["dry_run"])
        self.assertTrue(engine.doctor(heal=True)["healed"])
        engine.checkpoint("part", resource_ids=["a"])
        self.assertEqual(self.state.requests[-1][3]["resource_ids"], ["a"])
        with self.assertRaises(UreValidationError):
            engine.set_policy({"immutable_globs": "*.pem"})

    def test_cli_arguments(self) -> None:
        transport = CliTransport(storage=self.storage, binary_path=sys.executable)
        engine = RecoveryEngine(transport=transport)
        with patch.object(transport, "request_cli", return_value={}) as cli:
            engine.set_policy(
                {"require_approval": True, "retain_count": 5, "immutable_globs": [], "updated_at": "x"}
            )
            engine.set_policy({"immutable_globs": ["*.pem"], "retain_count": None})
            engine.prune(dry_run=True)
            engine.prune()
            engine.checkpoint("part", resource_ids=["a", "b"])
            for bad in ({"require_aproval": True}, {"immutable_globs": "*.pem"}):
                with self.assertRaises(UreValidationError):
                    engine.set_policy(bad)
        self.assertEqual(
            [c.args[0] for c in cli.call_args_list],
            [
                ["policy", "set", "--require-approval=true", "--retain-count=5", "--clear-immutable-globs"],
                ["policy", "set", "--immutable-glob", "*.pem"],
                ["checkpoint", "prune", "--dry-run"],
                ["checkpoint", "prune", "--yes"],
                ["checkpoint", "create", "--label", "part", "--resource", "a", "--resource", "b"],
            ],
        )

    def test_doctor_returns_unhealthy_report(self) -> None:
        engine = RecoveryEngine(storage=self.storage, binary_path=sys.executable)
        for out, healthy in (('{"healthy": false, "healed": true, "findings": []}', False), ('{"error": {"code": "ERR_IO"}}', None)):
            done = SimpleNamespace(returncode=1, stdout=out, stderr="")
            with patch("subprocess.run", return_value=done):
                if healthy is None:
                    with self.assertRaises(UreError):
                        engine.doctor()
                else:
                    self.assertEqual(engine.doctor(heal=True)["healthy"], healthy)

    def test_binary_in_current_directory(self) -> None:
        name = "ure-test.exe" if os.name == "nt" else "ure-test"
        target = Path(self.tmpdir.name) / name
        shutil.copy(sys.executable, target)
        before = os.getcwd()
        os.chdir(self.tmpdir.name)
        try:
            for given in (name, f"./{name}"):
                found = resolve_binary_path(given)
                self.assertTrue(os.path.isabs(found) and os.path.samefile(found, target))
        finally:
            os.chdir(before)

    def test_http_error_code_mapping(self) -> None:
        cases = [
            (400, {"error": {"code": "ERR_INVALID_INPUT", "message": "bad", "exit_code": 2}}, UreValidationError),
            (404, {"error": {"code": "ERR_NOT_FOUND", "message": "miss", "exit_code": 3}}, UreNotFoundError),
            (422, {"error": {"code": "ERR_INTEGRITY", "message": "corrupt", "exit_code": 4}}, UreIntegrityError),
            (403, {"error": {"code": "ERR_WORM_LOCKED", "message": "locked", "exit_code": 5}}, UrePolicyError),
            (502, {"error": {"code": "ERR_HEALTH_CHECK_FAILED", "message": "unhealthy", "exit_code": 6}}, UreHealthCheckError),
            (409, {"error": {"code": "ERR_LOCKED", "message": "busy", "exit_code": 7}}, UreLockError),
        ]
        with RecoveryEngine(
            storage=self.storage, endpoint=self.endpoint, api_token=self.token
        ) as engine:
            for http_status, body, expected_exc in cases:
                self.state.forced_error = (http_status, body)
                with self.assertRaises(expected_exc) as ctx:
                    engine.status()
                self.assertEqual(ctx.exception.http_status, http_status)

        with RecoveryEngine(
            storage=self.storage, endpoint=self.endpoint, api_token="wrong-token"
        ) as bad_engine:
            with self.assertRaises(UrePolicyError):
                bad_engine.status()

    def test_cli_exit_code_mapping(self) -> None:
        expected = {
            1: UreError,
            2: UreValidationError,
            3: UreNotFoundError,
            4: UreIntegrityError,
            5: UrePolicyError,
            6: UreHealthCheckError,
            7: UreLockError,
        }
        for code, exc_cls in expected.items():
            err = error_for_exit_code(code, f"exit {code}")
            self.assertIsInstance(err, exc_cls)
            self.assertEqual(err.exit_code, code)

        class FakeCompleted:
            def __init__(self, rc: int, stdout: str = "", stderr: str = "") -> None:
                self.returncode = rc
                self.stdout = stdout
                self.stderr = stderr

        transport = CliTransport(storage=self.storage, binary_path=sys.executable)
        with patch("subprocess.run", return_value=FakeCompleted(4, stdout='{"error":"bad hash","code":"ERR_INTEGRITY"}')):
            with self.assertRaises(UreIntegrityError) as ctx:
                transport.request_cli(["checkpoint", "verify", "chk-1"])
            self.assertIn("bad hash", str(ctx.exception))


class TestAsyncPythonSdkProtocol(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self) -> None:
        self.tmpdir = tempfile.TemporaryDirectory()
        self.storage = Path(self.tmpdir.name) / ".ure"
        self.storage.mkdir(parents=True)
        self.token = "tok_async_secret_0987654321"
        self.state = MockState(self.token)
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), make_handler(self.state))
        host, port = self.server.server_address
        self.endpoint = f"http://{host}:{port}"
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    async def asyncTearDown(self) -> None:
        import asyncio

        await asyncio.to_thread(self.server.shutdown)
        self.server.server_close()
        self.thread.join(timeout=3)
        self.tmpdir.cleanup()

    async def test_async_full_parity_and_guard(self) -> None:
        async with AsyncRecoveryEngine(
            storage=self.storage, endpoint=self.endpoint, api_token=self.token
        ) as engine:
            self.assertTrue((await engine.health_check())["ok"])
            await engine.initialize()
            res = await engine.register_resource("db", "sqlite", "./app.db")
            self.assertEqual(res.id, "db")

            async with engine.transaction("async-upgrade") as tx:
                await tx.add_compensation("undo-flag", "file_delete", "./.upgraded")
                chk = await engine.checkpoint("nested")
                self.assertTrue((await engine.verify(chk.id)).valid)
                reh = await engine.rehearsal(chk.id)
                self.assertTrue(reh.passed)
            self.assertEqual(self.state.transactions[tx.tx_id]["status"], "COMMITTED")

            with self.assertRaises(ValueError):
                async with engine.transaction("async-rollback") as tx2:
                    raise ValueError("rollback now")
            self.assertEqual(self.state.transactions[tx2.tx_id]["status"], "ABORTED")

            self.state.diff_override = {
                "base_id": "chk-tx-0003",
                "target_id": "working",
                "added": [],
                "modified": [],
                "deleted": ["a", "b", "c"],
                "entropy_delta": 0.0,
            }
            with self.assertRaises(UrePolicyError):
                async with AsyncAgentGuard(engine, label="rogue", max_deleted=1) as guard:
                    pass
            self.assertTrue(guard.reverted)

            @recoverable_task(engine, label="async-dec")
            async def async_task() -> str:
                return "ok"

            self.state.diff_override = None
            self.assertEqual(await async_task(), "ok")
            self.assertTrue((await engine.verify_audit()).valid)


if __name__ == "__main__":
    unittest.main()
