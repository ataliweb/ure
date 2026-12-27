"""Typed data models for URE CLI JSON-IPC and HTTP REST v1 responses."""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any


def _as_dict(value: Any) -> dict[str, Any]:
    return value if isinstance(value, dict) else {"value": value}


def _extract_diff_paths(items: Any) -> list[str]:
    if not isinstance(items, list):
        return []
    out: list[str] = []
    for item in items:
        if isinstance(item, dict):
            p = item.get("rel_path") or item.get("path") or ""
            if p:
                out.append(str(p))
        elif item is not None:
            out.append(str(item))
    return out


@dataclass(slots=True)
class HealthCheck:
    """Declarative post-recovery or rehearsal health probe."""

    kind: str  # "http" | "tcp" | "sqlite"
    target: str
    expected_status: int | None = None
    timeout_seconds: float | None = None

    def to_dict(self) -> dict[str, Any]:
        payload: dict[str, Any] = {"kind": self.kind, "target": self.target}
        if self.expected_status is not None:
            payload["expected_status"] = self.expected_status
        if self.timeout_seconds is not None:
            payload["timeout_ms"] = round(self.timeout_seconds * 1000)
        return payload


@dataclass(slots=True)
class Resource:
    """Explicitly registered protected resource."""

    id: str
    kind: str
    path: str
    exclude: list[str] = field(default_factory=list)
    dsn: str | None = None
    raw: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def from_dict(cls, data: Any) -> Resource:
        d = _as_dict(data)
        return cls(
            id=str(d.get("id") or d.get("resource_id") or ""),
            kind=str(d.get("kind") or ""),
            path=str(d.get("path") or ""),
            exclude=list(d.get("exclude") or d.get("excludes") or []),
            dsn=d.get("dsn"),
            raw=d,
        )


@dataclass(slots=True)
class Checkpoint:
    """Immutable Merkle-DAG point-in-time checkpoint."""

    id: str
    label: str = ""
    parent_id: str | None = None
    merkle_root: str = ""
    created_at: str = ""
    tags: dict[str, str] = field(default_factory=dict)
    signed: bool = False
    worm_until: str | None = None
    file_count: int = 0
    total_bytes: int = 0
    raw: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def from_dict(cls, data: Any) -> Checkpoint:
        outer = _as_dict(data)
        # Inspecting a checkpoint answers with {"record": ..., "manifest": ...}.
        d = _as_dict(outer["record"]) if outer.get("record") else outer
        tags_raw = d.get("tags") or {}
        tags = {str(k): str(v) for k, v in tags_raw.items()} if isinstance(tags_raw, dict) else {}
        return cls(
            id=str(d.get("id") or d.get("checkpoint_id") or ""),
            label=str(d.get("label") or ""),
            parent_id=d.get("parent_id") or None,
            merkle_root=str(d.get("merkle_root") or d.get("root_hash") or ""),
            created_at=str(d.get("created_at") or d.get("timestamp") or ""),
            tags=tags,
            signed=bool(d.get("signed") or d.get("signature")),
            worm_until=d.get("worm_until") or d.get("worm_retain_until") or None,
            file_count=int(d.get("file_count") or d.get("entries_count") or 0),
            total_bytes=int(
                d.get("total_bytes") or d.get("logical_bytes") or d.get("size_bytes") or 0
            ),
            raw=outer,
        )


@dataclass(slots=True)
class DiffReport:
    """Structural and entropy blast-radius diff between two states."""

    base_id: str = ""
    target_id: str = ""
    added: list[str] = field(default_factory=list)
    modified: list[str] = field(default_factory=list)
    deleted: list[str] = field(default_factory=list)
    entropy_delta: float = 0.0
    max_file_entropy_delta: float = 0.0
    immutable_violations: list[str] = field(default_factory=list)
    raw: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def from_dict(cls, data: Any) -> DiffReport:
        d = _as_dict(data)
        return cls(
            base_id=str(d.get("base_id") or d.get("base") or ""),
            target_id=str(d.get("target_id") or d.get("target") or ""),
            added=_extract_diff_paths(d.get("added")),
            modified=_extract_diff_paths(d.get("modified")),
            deleted=_extract_diff_paths(d.get("deleted")),
            entropy_delta=float(d.get("entropy_delta") or d.get("max_entropy_delta") or 0.0),
            max_file_entropy_delta=float(d.get("max_file_entropy_delta") or 0.0),
            immutable_violations=[str(p) for p in (d.get("immutable_violations") or [])],
            raw=d,
        )


@dataclass(slots=True)
class VerificationReport:
    """Cryptographic integrity and signature verification result."""

    valid: bool
    checkpoint_id: str = ""
    errors: list[str] = field(default_factory=list)
    checked_chunks: int = 0
    signature_valid: bool | None = None
    raw: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def from_dict(cls, data: Any) -> VerificationReport:
        d = _as_dict(data)
        valid_val = d.get("valid")
        if valid_val is None:
            valid_val = d.get("ok", False)
        return cls(
            valid=bool(valid_val),
            checkpoint_id=str(d.get("checkpoint_id") or d.get("id") or ""),
            errors=[str(e) for e in (d.get("errors") or [])],
            checked_chunks=int(
                d.get("checked_chunks")
                or d.get("chunks_verified")
                or d.get("verified_chunks")
                or 0
            ),
            signature_valid=d.get("signature_valid"),
            raw=d,
        )


@dataclass(slots=True)
class RecoveryPlan:
    """Dry-run recovery execution plan and conflict report.

    `actions` lists what a recovery would do per file ("restore" or "delete"); `conflicts` lists
    changed files that the policy marks as immutable.
    """

    checkpoint_id: str = ""
    requires_approval: bool = False
    actions: list[dict[str, Any]] = field(default_factory=list)
    conflicts: list[str] = field(default_factory=list)
    entropy_delta: float = 0.0
    policy_allowed: bool = True
    policy_reason: str = ""
    diff: DiffReport = field(default_factory=DiffReport)
    raw: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def from_dict(cls, data: Any) -> RecoveryPlan:
        d = _as_dict(data)
        diff = DiffReport.from_dict(d.get("diff") or {})
        # The diff runs from the checkpoint to the live files, so files added since then get deleted.
        actions = [{"action": "delete", "path": p} for p in diff.added]
        actions += [{"action": "restore", "path": p} for p in [*diff.modified, *diff.deleted]]
        return cls(
            checkpoint_id=str(d.get("checkpoint_id") or d.get("id") or ""),
            requires_approval=bool(d.get("requires_approval") or d.get("approval_required")),
            actions=list(d.get("actions") or d.get("changes") or actions),
            conflicts=[str(c) for c in (d.get("conflicts") or diff.immutable_violations)],
            entropy_delta=float(d.get("entropy_delta") or diff.entropy_delta),
            policy_allowed=bool(d.get("policy_allowed", True)),
            policy_reason=str(d.get("policy_reason") or ""),
            diff=diff,
            raw=d,
        )


@dataclass(slots=True)
class RecoveryResult:
    """Outcome of a two-phase WAIJ recovery execution."""

    status: str = ""
    operation_id: str = ""
    checkpoint_id: str = ""
    safety_checkpoint_id: str | None = None
    rolled_back: bool = False
    raw: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def from_dict(cls, data: Any) -> RecoveryResult:
        d = _as_dict(data)
        return cls(
            status=str(d.get("status") or d.get("state") or ""),
            operation_id=str(d.get("operation_id") or d.get("op_id") or ""),
            checkpoint_id=str(d.get("checkpoint_id") or d.get("target_checkpoint_id") or ""),
            safety_checkpoint_id=d.get("safety_checkpoint_id")
            or d.get("pre_recovery_checkpoint_id"),
            rolled_back=bool(d.get("rolled_back", False)),
            raw=d,
        )


@dataclass(slots=True)
class RehearsalReport:
    """Isolated sandbox recovery rehearsal certificate & RTO metrics."""

    passed: bool
    checkpoint_id: str = ""
    rto_ms: float = 0.0
    sandbox_path: str | None = None
    errors: list[str] = field(default_factory=list)
    raw: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def from_dict(cls, data: Any) -> RehearsalReport:
        d = _as_dict(data)
        passed_val = d.get("passed")
        if passed_val is None:
            passed_val = d.get("success")
        if passed_val is None:
            passed_val = d.get("valid", d.get("ok", False))
        return cls(
            passed=bool(passed_val),
            checkpoint_id=str(d.get("checkpoint_id") or d.get("id") or ""),
            rto_ms=float(
                d.get("rto_ms") or d.get("measured_rto_ms") or d.get("duration_ms") or 0.0
            ),
            sandbox_path=d.get("sandbox_path") or None,
            errors=[str(e) for e in (d.get("errors") or [])],
            raw=d,
        )


@dataclass(slots=True)
class AuditVerification:
    """Result of hash-chained tamper-evident audit ledger verification."""

    valid: bool
    entry_count: int = 0
    broken_at: int | None = None
    errors: list[str] = field(default_factory=list)
    raw: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def from_dict(cls, data: Any) -> AuditVerification:
        d = _as_dict(data)
        valid_val = d.get("valid")
        if valid_val is None:
            valid_val = d.get("ok", False)
        return cls(
            valid=bool(valid_val),
            entry_count=int(d.get("entry_count") or d.get("entries") or d.get("count") or 0),
            broken_at=d.get("broken_at") or d.get("broken_seq"),
            errors=[
                str(e)
                for e in (d.get("errors") or [d.get("failure_desc")])
                if e
            ],
            raw=d,
        )


@dataclass(slots=True)
class TransactionRecord:
    """Metadata describing a recovery transaction / saga."""

    id: str
    label: str = ""
    checkpoint_id: str = ""
    status: str = ""
    idempotency_key: str | None = None
    raw: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def from_dict(cls, data: Any) -> TransactionRecord:
        outer = _as_dict(data)
        # An abort answers with {"transaction": ..., "compensations": ..., "recovery": ...}.
        d = _as_dict(outer["transaction"]) if outer.get("transaction") else outer
        return cls(
            id=str(d.get("id") or d.get("tx_id") or ""),
            label=str(d.get("label") or ""),
            checkpoint_id=str(
                d.get("checkpoint_id") or d.get("baseline_checkpoint_id") or ""
            ),
            status=str(d.get("status") or d.get("state") or ""),
            idempotency_key=d.get("idempotency_key") or None,
            raw=outer,
        )
