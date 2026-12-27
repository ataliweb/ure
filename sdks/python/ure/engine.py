"""Synchronous and asynchronous RecoveryEngine clients for URE."""

from __future__ import annotations

import asyncio
import json
import os
import urllib.parse
from collections.abc import AsyncIterator, Iterator, Mapping, Sequence
from contextlib import asynccontextmanager, contextmanager
from typing import Any

from .errors import UreError
from .models import (
    AuditVerification,
    Checkpoint,
    DiffReport,
    HealthCheck,
    RecoveryPlan,
    RecoveryResult,
    RehearsalReport,
    Resource,
    TransactionRecord,
    VerificationReport,
)
from .transport import CliTransport, HttpTransport, Transport


def _extract_list(payload: Any, *keys: str) -> list[Any]:
    if isinstance(payload, list):
        return payload
    if isinstance(payload, dict):
        for key in keys:
            val = payload.get(key)
            if isinstance(val, list):
                return val
    return []


def _normalize_health_checks(
    health_checks: Sequence[HealthCheck | Mapping[str, Any]] | None,
) -> list[dict[str, Any]]:
    if not health_checks:
        return []
    out: list[dict[str, Any]] = []
    for item in health_checks:
        if isinstance(item, HealthCheck):
            out.append(item.to_dict())
        else:
            out.append(dict(item))
    return out


def _health_cli_flags(checks: list[dict[str, Any]], *, allow_tcp: bool = True) -> list[str]:
    flags: list[str] = []
    for item in checks:
        kind = str(item.get("kind", "")).lower()
        target = str(item.get("target") or item.get("url") or item.get("path") or "")
        if not target:
            continue
        if kind == "http":
            flags.extend(["--health-http", target])
        elif kind == "tcp" and allow_tcp:
            flags.extend(["--health-tcp", target])
        elif kind == "sqlite":
            flags.extend(["--health-sqlite", target])
    return flags


def _quote(seg: str) -> str:
    return urllib.parse.quote(seg, safe="")


class Transaction:
    """Active synchronous recovery transaction / saga handle."""

    def __init__(self, engine: RecoveryEngine, record: TransactionRecord) -> None:
        self._engine = engine
        self.record = record
        self.id = record.id
        self.tx_id = record.id
        self.label = record.label
        self.checkpoint_id = record.checkpoint_id
        self.status = record.status
        self.closed = False
        self.abort_error: BaseException | None = None

    def add_compensation(
        self,
        name: str,
        kind: str,
        target: str,
        *,
        method: str = "POST",
        payload: dict[str, Any] | str | None = None,
    ) -> dict[str, Any]:
        """Register an ordered idempotent compensating action for rollback."""
        res = self._engine._add_compensation(
            self.tx_id,
            name=name,
            kind=kind,
            target=target,
            method=method,
            payload=payload,
        )
        return res

    def commit(self) -> TransactionRecord:
        """Commit the transaction, finalizing state mutations."""
        rec = self._engine._commit_transaction(self.tx_id)
        self.record = rec
        self.status = rec.status or "COMMITTED"
        self.closed = True
        return rec

    def abort(self, *, approve: bool = False) -> TransactionRecord:
        """Abort the transaction and execute rollback + reverse compensations."""
        rec = self._engine._abort_transaction(self.tx_id, approve=approve)
        self.record = rec
        self.status = rec.status or "ABORTED"
        self.closed = True
        return rec


class AsyncTransaction:
    """Active asynchronous recovery transaction / saga handle."""

    def __init__(self, engine: AsyncRecoveryEngine, record: TransactionRecord) -> None:
        self._engine = engine
        self.record = record
        self.id = record.id
        self.tx_id = record.id
        self.label = record.label
        self.checkpoint_id = record.checkpoint_id
        self.status = record.status
        self.closed = False
        self.abort_error: BaseException | None = None

    async def add_compensation(
        self,
        name: str,
        kind: str,
        target: str,
        *,
        method: str = "POST",
        payload: dict[str, Any] | str | None = None,
    ) -> dict[str, Any]:
        return await asyncio.to_thread(
            self._engine._sync._add_compensation,
            self.tx_id,
            name=name,
            kind=kind,
            target=target,
            method=method,
            payload=payload,
        )

    async def commit(self) -> TransactionRecord:
        rec = await asyncio.to_thread(self._engine._sync._commit_transaction, self.tx_id)
        self.record = rec
        self.status = rec.status or "COMMITTED"
        self.closed = True
        return rec

    async def abort(self, *, approve: bool = False) -> TransactionRecord:
        rec = await asyncio.to_thread(
            self._engine._sync._abort_transaction, self.tx_id, approve=approve
        )
        self.record = rec
        self.status = rec.status or "ABORTED"
        self.closed = True
        return rec


class RecoveryEngine:
    """Synchronous Universal Recovery Engine client (CLI JSON-IPC or HTTP REST v1)."""

    def __init__(
        self,
        storage: str | os.PathLike[str] = "./.ure",
        *,
        endpoint: str | None = None,
        api_token: str | None = None,
        binary_path: str | os.PathLike[str] | None = None,
        retention: int | None = None,
        timeout: float = 120.0,
        transport: Transport | None = None,
    ) -> None:
        self.storage = str(storage)
        self.endpoint = endpoint
        self.retention = retention
        if transport is not None:
            self._transport = transport
        elif endpoint:
            self._transport = HttpTransport(
                endpoint,
                storage=self.storage,
                api_token=api_token,
                timeout=timeout,
            )
        else:
            self._transport = CliTransport(
                storage=self.storage,
                binary_path=binary_path,
                timeout=timeout,
            )

    @property
    def mode(self) -> str:
        return self._transport.mode

    def __enter__(self) -> RecoveryEngine:
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> None:
        self.close()

    def close(self) -> None:
        """Release any resources associated with the transport."""
        self._transport.close()

    # ------------------------------------------------------------------
    # Workspace lifecycle & diagnostics
    # ------------------------------------------------------------------

    def initialize(
        self,
        *,
        hash_algo: str | None = None,
        cipher: str | None = None,
        compression: str | None = None,
        retain_count: int | None = None,
    ) -> dict[str, Any]:
        """Initialize the workspace (CLI mode) or verify active daemon status (HTTP mode)."""
        effective_retain = retain_count if retain_count is not None else self.retention
        if self.mode == "http":
            return self.status()

        args = ["init"]
        if hash_algo:
            args.extend(["--hash", hash_algo])
        if cipher:
            args.extend(["--cipher", cipher])
        if compression:
            args.extend(["--compression", compression])
        if effective_retain is not None:
            args.extend(["--retain-count", str(effective_retain)])
        res = self._transport.request_cli(args)
        return res if isinstance(res, dict) else {"result": res}

    def status(self) -> dict[str, Any]:
        if self.mode == "http":
            res = self._transport.request_http("GET", "/v1/status")
        else:
            res = self._transport.request_cli(["status"])
        return res if isinstance(res, dict) else {"result": res}

    def health_check(self) -> dict[str, Any]:
        """Check daemon liveness (GET /v1/healthz without auth) or CLI workspace status."""
        if self.mode == "http":
            res = self._transport.request_http("GET", "/v1/healthz", auth=False)
            return res if isinstance(res, dict) else {"ok": bool(res)}
        st = self.status()
        if "ok" not in st:
            st = {"ok": True, **st}
        return st

    def history(self, *, limit: int | None = None) -> list[dict[str, Any]]:
        if self.mode == "http":
            query = {"limit": limit} if limit is not None else None
            res = self._transport.request_http("GET", "/v1/history", query=query)
        else:
            args = ["history"]
            if limit is not None:
                args.extend(["--limit", str(limit)])
            res = self._transport.request_cli(args)
        return [x if isinstance(x, dict) else {"value": x} for x in _extract_list(res, "history", "items", "events")]

    # ------------------------------------------------------------------
    # Resource Registry
    # ------------------------------------------------------------------

    def register_resource(
        self,
        resource_id: str,
        kind: str,
        path: str,
        *,
        exclude: Sequence[str] | None = None,
        dsn: str | None = None,
    ) -> Resource:
        excludes = list(exclude or [])
        if self.mode == "http":
            body: dict[str, Any] = {
                "id": resource_id,
                "kind": kind,
                "path": path,
                "exclude": excludes,
            }
            if dsn is not None:
                body["dsn"] = dsn
            res = self._transport.request_http("POST", "/v1/resources", body)
        else:
            args = ["resource", "add", "--id", resource_id, "--kind", kind, "--path", path]
            for pattern in excludes:
                args.extend(["--exclude", pattern])
            if dsn is not None:
                args.extend(["--dsn", dsn])
            res = self._transport.request_cli(args)
        return Resource.from_dict(res)

    def unregister_resource(self, resource_id: str) -> dict[str, Any]:
        if self.mode == "http":
            res = self._transport.request_http(
                "DELETE", f"/v1/resources/{_quote(resource_id)}"
            )
        else:
            res = self._transport.request_cli(["resource", "remove", resource_id])
        return res if isinstance(res, dict) else {"ok": True}

    def list_resources(self) -> list[Resource]:
        if self.mode == "http":
            res = self._transport.request_http("GET", "/v1/resources")
        else:
            res = self._transport.request_cli(["resource", "list"])
        return [Resource.from_dict(item) for item in _extract_list(res, "resources", "items")]

    # ------------------------------------------------------------------
    # Checkpoint Lifecycle
    # ------------------------------------------------------------------

    def checkpoint(
        self,
        label: str = "",
        *,
        tags: Mapping[str, str] | None = None,
        parent_id: str | None = None,
        sign_key: str | None = None,
        worm_hours: int | None = None,
    ) -> Checkpoint:
        tag_dict = {str(k): str(v) for k, v in (tags or {}).items()}
        if self.mode == "http":
            body: dict[str, Any] = {"label": label, "tags": tag_dict}
            if parent_id:
                body["parent_id"] = parent_id
            if sign_key:
                body["sign_key"] = sign_key
            if worm_hours is not None:
                body["worm_hours"] = worm_hours
            res = self._transport.request_http("POST", "/v1/checkpoints", body)
        else:
            args = ["checkpoint", "create"]
            if label:
                args.extend(["--label", label])
            for k, v in tag_dict.items():
                args.extend(["--tag", f"{k}={v}"])
            if parent_id:
                args.extend(["--parent", parent_id])
            if sign_key:
                args.extend(["--sign-key", sign_key])
            if worm_hours is not None:
                args.extend(["--worm-hours", str(worm_hours)])
            res = self._transport.request_cli(args)
        return Checkpoint.from_dict(res)

    def list_checkpoints(self) -> list[Checkpoint]:
        if self.mode == "http":
            res = self._transport.request_http("GET", "/v1/checkpoints")
        else:
            res = self._transport.request_cli(["checkpoint", "list"])
        return [
            Checkpoint.from_dict(item)
            for item in _extract_list(res, "checkpoints", "items")
        ]

    def inspect(self, checkpoint_id: str) -> Checkpoint:
        if self.mode == "http":
            res = self._transport.request_http(
                "GET", f"/v1/checkpoints/{_quote(checkpoint_id)}"
            )
        else:
            res = self._transport.request_cli(["checkpoint", "inspect", checkpoint_id])
        return Checkpoint.from_dict(res)

    def diff(self, base_id: str, target_id: str = "working") -> DiffReport:
        if self.mode == "http":
            res = self._transport.request_http(
                "GET", f"/v1/checkpoints/{_quote(base_id)}/diff/{_quote(target_id)}"
            )
        else:
            res = self._transport.request_cli(["checkpoint", "diff", base_id, target_id])
        return DiffReport.from_dict(res)

    def verify(
        self, checkpoint_id: str, *, pub_key: str | None = None
    ) -> VerificationReport:
        if self.mode == "http":
            body: dict[str, Any] = {}
            if pub_key:
                body["pub_key"] = pub_key
            res = self._transport.request_http(
                "POST", f"/v1/checkpoints/{_quote(checkpoint_id)}/verify", body
            )
        else:
            args = ["checkpoint", "verify", checkpoint_id]
            if pub_key:
                args.extend(["--pub-key", pub_key])
            res = self._transport.request_cli(args)
        return VerificationReport.from_dict(res)

    def delete_checkpoint(self, checkpoint_id: str, *, yes: bool = True) -> dict[str, Any]:
        if self.mode == "http":
            res = self._transport.request_http(
                "DELETE", f"/v1/checkpoints/{_quote(checkpoint_id)}"
            )
        else:
            args = ["checkpoint", "delete", checkpoint_id]
            if yes:
                args.append("--yes")
            res = self._transport.request_cli(args)
        return res if isinstance(res, dict) else {"ok": True}

    def gc(self, *, dry_run: bool = False) -> dict[str, Any]:
        if self.mode == "http":
            res = self._transport.request_http("POST", "/v1/gc", {"dry_run": dry_run})
        else:
            args = ["gc"]
            if dry_run:
                args.append("--dry-run")
            res = self._transport.request_cli(args)
        return res if isinstance(res, dict) else {"result": res}

    # ------------------------------------------------------------------
    # Recovery & Isolated Rehearsal
    # ------------------------------------------------------------------

    def plan_recovery(self, checkpoint_id: str) -> RecoveryPlan:
        if self.mode == "http":
            res = self._transport.request_http(
                "POST", "/v1/recovery/plan", {"checkpoint_id": checkpoint_id}
            )
        else:
            res = self._transport.request_cli(["recovery", "plan", checkpoint_id])
        return RecoveryPlan.from_dict(res)

    def recover(
        self,
        checkpoint_id: str,
        *,
        approve: bool = False,
        skip_safety: bool = False,
        health_checks: Sequence[HealthCheck | Mapping[str, Any]] | None = None,
    ) -> RecoveryResult:
        checks = _normalize_health_checks(health_checks)
        if self.mode == "http":
            body: dict[str, Any] = {
                "checkpoint_id": checkpoint_id,
                "approve": approve,
                "skip_safety": skip_safety,
            }
            if checks:
                body["health_checks"] = checks
            res = self._transport.request_http("POST", "/v1/recovery/execute", body)
        else:
            args = ["recovery", "execute", checkpoint_id]
            if approve:
                args.append("--approve")
            if skip_safety:
                args.append("--skip-safety")
            args.extend(_health_cli_flags(checks, allow_tcp=True))
            res = self._transport.request_cli(args)
        return RecoveryResult.from_dict(res)

    def rehearsal(
        self,
        checkpoint_id: str,
        *,
        keep_sandbox: bool = False,
        health_checks: Sequence[HealthCheck | Mapping[str, Any]] | None = None,
    ) -> RehearsalReport:
        checks = _normalize_health_checks(health_checks)
        if self.mode == "http":
            body: dict[str, Any] = {
                "checkpoint_id": checkpoint_id,
                "keep_sandbox": keep_sandbox,
            }
            if checks:
                body["health_checks"] = checks
            res = self._transport.request_http("POST", "/v1/recovery/rehearsal", body)
        else:
            args = ["recovery", "rehearsal", checkpoint_id]
            if keep_sandbox:
                args.append("--keep-sandbox")
            args.extend(_health_cli_flags(checks, allow_tcp=False))
            res = self._transport.request_cli(args)
        return RehearsalReport.from_dict(res)

    # ------------------------------------------------------------------
    # Transactions / Distributed Sagas
    # ------------------------------------------------------------------

    def begin_transaction(
        self,
        label: str,
        *,
        idempotency_key: str | None = None,
    ) -> Transaction:
        if self.mode == "http":
            body: dict[str, Any] = {"label": label}
            if idempotency_key:
                body["idempotency_key"] = idempotency_key
            res = self._transport.request_http("POST", "/v1/transactions", body)
        else:
            args = ["tx", "begin", "--label", label]
            if idempotency_key:
                args.extend(["--idempotency-key", idempotency_key])
            res = self._transport.request_cli(args)
        return Transaction(self, TransactionRecord.from_dict(res))

    def list_transactions(self) -> list[TransactionRecord]:
        if self.mode == "http":
            res = self._transport.request_http("GET", "/v1/transactions")
        else:
            res = self._transport.request_cli(["tx", "list"])
        return [
            TransactionRecord.from_dict(item)
            for item in _extract_list(res, "transactions", "items")
        ]

    def _add_compensation(
        self,
        tx_id: str,
        *,
        name: str,
        kind: str,
        target: str,
        method: str = "POST",
        payload: dict[str, Any] | str | None = None,
    ) -> dict[str, Any]:
        payload_str: str | None = None
        if isinstance(payload, dict):
            payload_str = json.dumps(payload)
        elif isinstance(payload, str):
            payload_str = payload

        if self.mode == "http":
            body: dict[str, Any] = {
                "name": name,
                "kind": kind,
                "target": target,
                "method": method,
            }
            if payload is not None:
                body["payload"] = payload
            res = self._transport.request_http(
                "POST", f"/v1/transactions/{_quote(tx_id)}/compensations", body
            )
        else:
            args = [
                "tx",
                "compensate",
                tx_id,
                "--name",
                name,
                "--kind",
                kind,
                "--target",
                target,
                "--method",
                method,
            ]
            if payload_str is not None:
                args.extend(["--payload", payload_str])
            res = self._transport.request_cli(args)
        return res if isinstance(res, dict) else {"result": res}

    def _commit_transaction(self, tx_id: str) -> TransactionRecord:
        if self.mode == "http":
            res = self._transport.request_http(
                "POST", f"/v1/transactions/{_quote(tx_id)}/commit", {}
            )
        else:
            res = self._transport.request_cli(["tx", "commit", tx_id])
        return TransactionRecord.from_dict(res)

    def _abort_transaction(self, tx_id: str, *, approve: bool = False) -> TransactionRecord:
        if self.mode == "http":
            res = self._transport.request_http(
                "POST",
                f"/v1/transactions/{_quote(tx_id)}/abort",
                {"approve": approve},
            )
        else:
            args = ["tx", "abort", tx_id]
            if approve:
                args.append("--approve")
            res = self._transport.request_cli(args)
        return TransactionRecord.from_dict(res)

    @contextmanager
    def transaction(
        self,
        label: str,
        *,
        idempotency_key: str | None = None,
        approve_on_abort: bool = True,
    ) -> Iterator[Transaction]:
        """Context manager that commits on clean exit and aborts/rolls back on exception."""
        tx = self.begin_transaction(label, idempotency_key=idempotency_key)
        try:
            yield tx
        except BaseException as exc:
            if not tx.closed:
                try:
                    tx.abort(approve=approve_on_abort)
                except UreError as abort_err:
                    tx.abort_error = abort_err
                    if hasattr(exc, "add_note"):
                        exc.add_note(f"URE transaction abort failed: {abort_err}")
            raise
        else:
            if not tx.closed:
                tx.commit()

    # ------------------------------------------------------------------
    # Policy & Tamper-Evident Audit
    # ------------------------------------------------------------------

    def get_policy(self) -> dict[str, Any]:
        if self.mode == "http":
            res = self._transport.request_http("GET", "/v1/policy")
        else:
            res = self._transport.request_cli(["policy", "show"])
        return res if isinstance(res, dict) else {"result": res}

    def set_policy(self, updates: Mapping[str, Any]) -> dict[str, Any]:
        if self.mode == "http":
            res = self._transport.request_http("PUT", "/v1/policy", dict(updates))
        else:
            args = ["policy", "set"]
            flag_map = {
                "require_approval": "--require-approval",
                "require_signed": "--require-signed",
                "max_recoveries_per_hour": "--max-recoveries-per-hour",
                "retain_count": "--retain-count",
                "retain_max_age_hours": "--retain-max-age-hours",
                "max_entropy_delta": "--max-entropy-delta",
            }
            for key, value in updates.items():
                if key == "immutable_globs" and isinstance(value, Sequence):
                    for glob in value:
                        args.extend(["--immutable-glob", str(glob)])
                elif key in flag_map and value is not None:
                    flag = flag_map[key]
                    if isinstance(value, bool):
                        args.append(f"{flag}={'true' if value else 'false'}")
                    else:
                        args.extend([flag, str(value)])
            res = self._transport.request_cli(args)
        return res if isinstance(res, dict) else {"result": res}

    def verify_audit(self) -> AuditVerification:
        if self.mode == "http":
            res = self._transport.request_http("GET", "/v1/audit/verify")
        else:
            res = self._transport.request_cli(["audit", "verify"])
        return AuditVerification.from_dict(res)

    def list_audit(self, *, limit: int | None = None) -> list[dict[str, Any]]:
        if self.mode == "http":
            query = {"limit": limit} if limit is not None else None
            res = self._transport.request_http("GET", "/v1/audit", query=query)
        else:
            args = ["audit", "list"]
            if limit is not None:
                args.extend(["--limit", str(limit)])
            res = self._transport.request_cli(args)
        return [
            x if isinstance(x, dict) else {"value": x}
            for x in _extract_list(res, "entries", "events", "audit", "items")
        ]

    # ------------------------------------------------------------------
    # OS-Level AI Agent Guard (CLI IPC)
    # ------------------------------------------------------------------

    def agent_guard(
        self,
        command: Sequence[str],
        *,
        label: str,
        deny_globs: Sequence[str] | None = None,
        max_deleted: int | None = None,
        max_entropy_delta: float | None = None,
        auto_revert: bool = True,
    ) -> dict[str, Any]:
        """Run an external command inside `ure agent guard` (CLI mode only)."""
        args = ["agent", "guard", "--label", label]
        for glob in deny_globs or []:
            args.extend(["--deny-glob", glob])
        if max_deleted is not None:
            args.extend(["--max-deleted", str(max_deleted)])
        if max_entropy_delta is not None:
            args.extend(["--max-entropy-delta", str(max_entropy_delta)])
        args.append(f"--auto-revert={'true' if auto_revert else 'false'}")
        args.append("--")
        args.extend(command)
        res = self._transport.request_cli(args)
        return res if isinstance(res, dict) else {"result": res}


class AsyncRecoveryEngine:
    """Asynchronous Universal Recovery Engine client with full RecoveryEngine parity."""

    def __init__(
        self,
        storage: str | os.PathLike[str] = "./.ure",
        *,
        endpoint: str | None = None,
        api_token: str | None = None,
        binary_path: str | os.PathLike[str] | None = None,
        retention: int | None = None,
        timeout: float = 120.0,
        transport: Transport | None = None,
    ) -> None:
        self._sync = RecoveryEngine(
            storage=storage,
            endpoint=endpoint,
            api_token=api_token,
            binary_path=binary_path,
            retention=retention,
            timeout=timeout,
            transport=transport,
        )
        self.storage = self._sync.storage
        self.endpoint = self._sync.endpoint

    @property
    def mode(self) -> str:
        return self._sync.mode

    async def __aenter__(self) -> AsyncRecoveryEngine:
        return self

    async def __aexit__(self, exc_type: Any, exc: Any, tb: Any) -> None:
        await self.close()

    async def close(self) -> None:
        await asyncio.to_thread(self._sync.close)

    async def initialize(
        self,
        *,
        hash_algo: str | None = None,
        cipher: str | None = None,
        compression: str | None = None,
        retain_count: int | None = None,
    ) -> dict[str, Any]:
        return await asyncio.to_thread(
            self._sync.initialize,
            hash_algo=hash_algo,
            cipher=cipher,
            compression=compression,
            retain_count=retain_count,
        )

    async def status(self) -> dict[str, Any]:
        return await asyncio.to_thread(self._sync.status)

    async def health_check(self) -> dict[str, Any]:
        return await asyncio.to_thread(self._sync.health_check)

    async def history(self, *, limit: int | None = None) -> list[dict[str, Any]]:
        return await asyncio.to_thread(self._sync.history, limit=limit)

    async def register_resource(
        self,
        resource_id: str,
        kind: str,
        path: str,
        *,
        exclude: Sequence[str] | None = None,
        dsn: str | None = None,
    ) -> Resource:
        return await asyncio.to_thread(
            self._sync.register_resource,
            resource_id,
            kind,
            path,
            exclude=exclude,
            dsn=dsn,
        )

    async def unregister_resource(self, resource_id: str) -> dict[str, Any]:
        return await asyncio.to_thread(self._sync.unregister_resource, resource_id)

    async def list_resources(self) -> list[Resource]:
        return await asyncio.to_thread(self._sync.list_resources)

    async def checkpoint(
        self,
        label: str = "",
        *,
        tags: Mapping[str, str] | None = None,
        parent_id: str | None = None,
        sign_key: str | None = None,
        worm_hours: int | None = None,
    ) -> Checkpoint:
        return await asyncio.to_thread(
            self._sync.checkpoint,
            label,
            tags=tags,
            parent_id=parent_id,
            sign_key=sign_key,
            worm_hours=worm_hours,
        )

    async def list_checkpoints(self) -> list[Checkpoint]:
        return await asyncio.to_thread(self._sync.list_checkpoints)

    async def inspect(self, checkpoint_id: str) -> Checkpoint:
        return await asyncio.to_thread(self._sync.inspect, checkpoint_id)

    async def diff(self, base_id: str, target_id: str = "working") -> DiffReport:
        return await asyncio.to_thread(self._sync.diff, base_id, target_id)

    async def verify(
        self, checkpoint_id: str, *, pub_key: str | None = None
    ) -> VerificationReport:
        return await asyncio.to_thread(self._sync.verify, checkpoint_id, pub_key=pub_key)

    async def delete_checkpoint(
        self, checkpoint_id: str, *, yes: bool = True
    ) -> dict[str, Any]:
        return await asyncio.to_thread(
            self._sync.delete_checkpoint, checkpoint_id, yes=yes
        )

    async def gc(self, *, dry_run: bool = False) -> dict[str, Any]:
        return await asyncio.to_thread(self._sync.gc, dry_run=dry_run)

    async def plan_recovery(self, checkpoint_id: str) -> RecoveryPlan:
        return await asyncio.to_thread(self._sync.plan_recovery, checkpoint_id)

    async def recover(
        self,
        checkpoint_id: str,
        *,
        approve: bool = False,
        skip_safety: bool = False,
        health_checks: Sequence[HealthCheck | Mapping[str, Any]] | None = None,
    ) -> RecoveryResult:
        return await asyncio.to_thread(
            self._sync.recover,
            checkpoint_id,
            approve=approve,
            skip_safety=skip_safety,
            health_checks=health_checks,
        )

    async def rehearsal(
        self,
        checkpoint_id: str,
        *,
        keep_sandbox: bool = False,
        health_checks: Sequence[HealthCheck | Mapping[str, Any]] | None = None,
    ) -> RehearsalReport:
        return await asyncio.to_thread(
            self._sync.rehearsal,
            checkpoint_id,
            keep_sandbox=keep_sandbox,
            health_checks=health_checks,
        )

    async def begin_transaction(
        self,
        label: str,
        *,
        idempotency_key: str | None = None,
    ) -> AsyncTransaction:
        tx = await asyncio.to_thread(
            self._sync.begin_transaction, label, idempotency_key=idempotency_key
        )
        return AsyncTransaction(self, tx.record)

    async def list_transactions(self) -> list[TransactionRecord]:
        return await asyncio.to_thread(self._sync.list_transactions)

    @asynccontextmanager
    async def transaction(
        self,
        label: str,
        *,
        idempotency_key: str | None = None,
        approve_on_abort: bool = True,
    ) -> AsyncIterator[AsyncTransaction]:
        tx = await self.begin_transaction(label, idempotency_key=idempotency_key)
        try:
            yield tx
        except BaseException as exc:
            if not tx.closed:
                try:
                    await tx.abort(approve=approve_on_abort)
                except UreError as abort_err:
                    tx.abort_error = abort_err
                    if hasattr(exc, "add_note"):
                        exc.add_note(f"URE async transaction abort failed: {abort_err}")
            raise
        else:
            if not tx.closed:
                await tx.commit()

    async def get_policy(self) -> dict[str, Any]:
        return await asyncio.to_thread(self._sync.get_policy)

    async def set_policy(self, updates: Mapping[str, Any]) -> dict[str, Any]:
        return await asyncio.to_thread(self._sync.set_policy, updates)

    async def verify_audit(self) -> AuditVerification:
        return await asyncio.to_thread(self._sync.verify_audit)

    async def list_audit(self, *, limit: int | None = None) -> list[dict[str, Any]]:
        return await asyncio.to_thread(self._sync.list_audit, limit=limit)

    async def agent_guard(
        self,
        command: Sequence[str],
        *,
        label: str,
        deny_globs: Sequence[str] | None = None,
        max_deleted: int | None = None,
        max_entropy_delta: float | None = None,
        auto_revert: bool = True,
    ) -> dict[str, Any]:
        return await asyncio.to_thread(
            self._sync.agent_guard,
            command,
            label=label,
            deny_globs=deny_globs,
            max_deleted=max_deleted,
            max_entropy_delta=max_entropy_delta,
            auto_revert=auto_revert,
        )
