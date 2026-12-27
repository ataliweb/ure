"""AI agent containment guards and decorators built on URE transactions."""

from __future__ import annotations

import functools
import inspect
import os
import re
from collections.abc import Callable, Sequence
from typing import Any, ParamSpec, TypeVar

from .engine import AsyncRecoveryEngine, AsyncTransaction, RecoveryEngine, Transaction
from .errors import UrePolicyError
from .models import DiffReport

P = ParamSpec("P")
R = TypeVar("R")


def _segment_matches(segment: str, pattern: str) -> bool:
    out = ""
    for token in re.findall(r"\[\^?[^\]]+\]|.", pattern, re.DOTALL):
        if token == "*":
            out += ".*"
        elif token == "?":
            out += "."
        elif len(token) > 1:
            negate = token.startswith("[^")
            body = re.sub(r"([^\w-])", r"\\\1", token[2 if negate else 1 : -1])
            out += f"[{'^' if negate else ''}{body}]"
        else:
            out += re.escape(token)
    return re.fullmatch(out, segment, re.DOTALL) is not None


def _segments_match(path: list[str], pattern: list[str]) -> bool:
    if not pattern:
        return not path
    if pattern[0] == "**":
        return _segments_match(path, pattern[1:]) or (
            bool(path) and _segments_match(path[1:], pattern)
        )
    return (
        bool(path)
        and _segment_matches(path[0], pattern[0])
        and _segments_match(path[1:], pattern[1:])
    )


def _matches_glob(path: str, pattern: str) -> bool:
    """Same rules as the engine: `*` stays inside a directory, `**` spans any number of them, and a
    pattern without a slash also matches the file name in any directory."""
    path = path.replace("\\", "/")
    pattern = pattern.strip().replace("\\", "/")
    if os.name == "nt":
        path, pattern = path.lower(), pattern.lower()
    if not pattern:
        return False
    parts = path.split("/")
    return _segments_match(parts, pattern.split("/")) or (
        "/" not in pattern and _segments_match(parts[-1:], [pattern])
    )


def _enforce_blast_radius(
    diff: DiffReport,
    *,
    deny_globs: Sequence[str],
    max_deleted: int | None,
    max_entropy_delta: float | None,
) -> None:
    violations: list[str] = []
    touched = [*diff.added, *diff.modified, *diff.deleted]
    for path in touched:
        norm = path.replace("\\", "/")
        for pattern in deny_globs:
            if _matches_glob(norm, pattern):
                violations.append(f"Protected path touched ({pattern}): {norm}")
    for path in diff.immutable_violations:
        violations.append(f"Immutable path touched: {path}")
    if max_deleted is not None and len(diff.deleted) > max_deleted:
        violations.append(
            f"Deleted file count {len(diff.deleted)} exceeds max_deleted={max_deleted}"
        )
    # One encrypted file among many barely moves the average, so the worst single file counts too.
    entropy_delta = max(diff.entropy_delta, diff.max_file_entropy_delta)
    if max_entropy_delta is not None and entropy_delta > max_entropy_delta:
        violations.append(
            f"Entropy delta {entropy_delta:.4f} exceeds max_entropy_delta={max_entropy_delta}"
        )
    if violations:
        raise UrePolicyError(
            "Agent blast-radius policy violation: " + "; ".join(violations),
            code="ERR_BLAST_RADIUS",
            details={"violations": violations},
        )


class AgentGuard:
    """Synchronous guardrail context manager for autonomous AI agent tasks."""

    def __init__(
        self,
        engine: RecoveryEngine,
        *,
        label: str,
        deny_globs: Sequence[str] | None = None,
        max_deleted: int | None = None,
        max_entropy_delta: float | None = None,
        approve_on_abort: bool = True,
    ) -> None:
        self.engine = engine
        self.label = label
        self.deny_globs = list(deny_globs or [])
        self.max_deleted = max_deleted
        self.max_entropy_delta = max_entropy_delta
        self.approve_on_abort = approve_on_abort
        self.tx: Transaction | None = None
        self.diff_report: DiffReport | None = None
        self.reverted = False

    def __enter__(self) -> AgentGuard:
        self.tx = self.engine.begin_transaction(self.label)
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> bool:
        assert self.tx is not None
        if exc is not None:
            if not self.tx.closed:
                self.tx.abort(approve=self.approve_on_abort)
                self.reverted = True
            return False

        try:
            if self.tx.checkpoint_id:
                self.diff_report = self.engine.diff(self.tx.checkpoint_id, "working")
                _enforce_blast_radius(
                    self.diff_report,
                    deny_globs=self.deny_globs,
                    max_deleted=self.max_deleted,
                    max_entropy_delta=self.max_entropy_delta,
                )
        except BaseException:
            # Changes that cannot be inspected cannot be trusted either.
            if not self.tx.closed:
                self.tx.abort(approve=self.approve_on_abort)
                self.reverted = True
            raise

        if not self.tx.closed:
            self.tx.commit()
        return False


class AsyncAgentGuard:
    """Asynchronous guardrail context manager for autonomous AI agent tasks."""

    def __init__(
        self,
        engine: AsyncRecoveryEngine,
        *,
        label: str,
        deny_globs: Sequence[str] | None = None,
        max_deleted: int | None = None,
        max_entropy_delta: float | None = None,
        approve_on_abort: bool = True,
    ) -> None:
        self.engine = engine
        self.label = label
        self.deny_globs = list(deny_globs or [])
        self.max_deleted = max_deleted
        self.max_entropy_delta = max_entropy_delta
        self.approve_on_abort = approve_on_abort
        self.tx: AsyncTransaction | None = None
        self.diff_report: DiffReport | None = None
        self.reverted = False

    async def __aenter__(self) -> AsyncAgentGuard:
        self.tx = await self.engine.begin_transaction(self.label)
        return self

    async def __aexit__(self, exc_type: Any, exc: Any, tb: Any) -> bool:
        assert self.tx is not None
        if exc is not None:
            if not self.tx.closed:
                await self.tx.abort(approve=self.approve_on_abort)
                self.reverted = True
            return False

        try:
            if self.tx.checkpoint_id:
                self.diff_report = await self.engine.diff(self.tx.checkpoint_id, "working")
                _enforce_blast_radius(
                    self.diff_report,
                    deny_globs=self.deny_globs,
                    max_deleted=self.max_deleted,
                    max_entropy_delta=self.max_entropy_delta,
                )
        except BaseException:
            # Changes that cannot be inspected cannot be trusted either.
            if not self.tx.closed:
                await self.tx.abort(approve=self.approve_on_abort)
                self.reverted = True
            raise

        if not self.tx.closed:
            await self.tx.commit()
        return False


def recoverable_task(
    engine: RecoveryEngine | AsyncRecoveryEngine,
    *,
    label: str | None = None,
    deny_globs: Sequence[str] | None = None,
    max_deleted: int | None = None,
    max_entropy_delta: float | None = None,
    approve_on_abort: bool = True,
) -> Callable[[Callable[P, R]], Callable[P, R]]:
    """Decorator wrapping sync or async functions inside a guarded URE AgentGuard."""

    def decorator(fn: Callable[P, R]) -> Callable[P, R]:
        task_label = label or f"agent-task:{fn.__name__}"

        if inspect.iscoroutinefunction(fn):
            @functools.wraps(fn)
            async def async_wrapper(*args: P.args, **kwargs: P.kwargs) -> Any:
                if isinstance(engine, AsyncRecoveryEngine):
                    async with AsyncAgentGuard(
                        engine,
                        label=task_label,
                        deny_globs=deny_globs,
                        max_deleted=max_deleted,
                        max_entropy_delta=max_entropy_delta,
                        approve_on_abort=approve_on_abort,
                    ):
                        return await fn(*args, **kwargs)
                with AgentGuard(
                    engine,
                    label=task_label,
                    deny_globs=deny_globs,
                    max_deleted=max_deleted,
                    max_entropy_delta=max_entropy_delta,
                    approve_on_abort=approve_on_abort,
                ):
                    return await fn(*args, **kwargs)

            return async_wrapper  # type: ignore[return-value]

        @functools.wraps(fn)
        def sync_wrapper(*args: P.args, **kwargs: P.kwargs) -> R:
            if not isinstance(engine, RecoveryEngine):
                raise TypeError(
                    "Synchronous @recoverable_task functions require RecoveryEngine "
                    "(use an async function with AsyncRecoveryEngine)."
                )
            with AgentGuard(
                engine,
                label=task_label,
                deny_globs=deny_globs,
                max_deleted=max_deleted,
                max_entropy_delta=max_entropy_delta,
                approve_on_abort=approve_on_abort,
            ):
                return fn(*args, **kwargs)

        return sync_wrapper

    return decorator
