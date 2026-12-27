"""Typed exception hierarchy aligned with URE CLI exit codes 0..7."""

from __future__ import annotations

from typing import Any


class UreError(Exception):
    """Base error for all Universal Recovery Engine failures (exit code 1)."""

    exit_code: int = 1
    default_code: str = "ERR_INTERNAL"

    def __init__(
        self,
        message: str,
        *,
        code: str | None = None,
        exit_code: int | None = None,
        http_status: int | None = None,
        details: Any = None,
    ) -> None:
        super().__init__(message)
        self.message = message
        self.code = code or self.default_code
        self.exit_code = self.exit_code if exit_code is None else exit_code
        self.http_status = http_status
        self.details = details

    def __repr__(self) -> str:
        return (
            f"{self.__class__.__name__}(message={self.message!r}, "
            f"code={self.code!r}, exit_code={self.exit_code})"
        )


class UreValidationError(UreError):
    """Invalid input, usage, or configuration error (exit code 2)."""

    exit_code = 2
    default_code = "ERR_INVALID_INPUT"


class UreNotFoundError(UreError):
    """Resource, checkpoint, or transaction not found (exit code 3)."""

    exit_code = 3
    default_code = "ERR_NOT_FOUND"


class UreIntegrityError(UreError):
    """Cryptographic integrity, signature, or decryption failure (exit code 4)."""

    exit_code = 4
    default_code = "ERR_INTEGRITY"


class UrePolicyError(UreError):
    """Policy violation, approval required, WORM lock, or blast-radius breach (exit code 5)."""

    exit_code = 5
    default_code = "ERR_POLICY"


class UreHealthCheckError(UreError):
    """Post-recovery health probe failed and auto-rollback executed (exit code 6)."""

    exit_code = 6
    default_code = "ERR_HEALTH_CHECK_FAILED"


class UreLockError(UreError):
    """Workspace concurrency lock contention (exit code 7)."""

    exit_code = 7
    default_code = "ERR_LOCKED"


_EXIT_CODE_MAP: dict[int, type[UreError]] = {
    1: UreError,
    2: UreValidationError,
    3: UreNotFoundError,
    4: UreIntegrityError,
    5: UrePolicyError,
    6: UreHealthCheckError,
    7: UreLockError,
}

_ERROR_CODE_PREFIX_MAP: list[tuple[tuple[str, ...], type[UreError]]] = [
    (("ERR_INVALID", "ERR_CONFIG", "ERR_VALIDATION"), UreValidationError),
    (("ERR_NOT_FOUND",), UreNotFoundError),
    (("ERR_INTEGRITY", "ERR_SIGNATURE", "ERR_CRYPTO", "ERR_DECRYPT"), UreIntegrityError),
    (("ERR_POLICY", "ERR_APPROVAL", "ERR_WORM", "ERR_BLAST"), UrePolicyError),
    (("ERR_HEALTH",), UreHealthCheckError),
    (("ERR_LOCK",), UreLockError),
]

_HTTP_STATUS_MAP: dict[int, type[UreError]] = {
    400: UreValidationError,
    401: UrePolicyError,
    403: UrePolicyError,
    404: UreNotFoundError,
    409: UreLockError,
    422: UreIntegrityError,
    423: UreLockError,
    428: UrePolicyError,
    429: UrePolicyError,
    502: UreHealthCheckError,
}


def error_for_exit_code(
    exit_code: int,
    message: str,
    *,
    code: str | None = None,
    http_status: int | None = None,
    details: Any = None,
) -> UreError:
    """Instantiate the most specific UreError subclass for a CLI exit code."""
    exc_cls = _EXIT_CODE_MAP.get(exit_code, UreError)
    if exc_cls is UreError and code:
        upper = code.upper()
        for prefixes, candidate in _ERROR_CODE_PREFIX_MAP:
            if any(upper.startswith(p) for p in prefixes):
                exc_cls = candidate
                break
    return exc_cls(
        message,
        code=code,
        exit_code=exit_code,
        http_status=http_status,
        details=details,
    )


def error_for_http_response(status: int, payload: Any, fallback_text: str = "") -> UreError:
    """Map an HTTP REST v1 error response body and status code to a UreError."""
    message = fallback_text or f"URE HTTP error {status}"
    code: str | None = None
    exit_code: int | None = None
    details: Any = None

    if isinstance(payload, dict):
        err = payload.get("error")
        if isinstance(err, dict):
            message = str(err.get("message") or message)
            if err.get("code") is not None:
                code = str(err["code"])
            if isinstance(err.get("exit_code"), int):
                exit_code = err["exit_code"]
            details = err.get("details") or payload
        elif isinstance(err, str):
            message = err
            if payload.get("code") is not None:
                code = str(payload["code"])
            if isinstance(payload.get("exit_code"), int):
                exit_code = payload["exit_code"]
            details = payload.get("details")
        else:
            message = str(payload.get("message") or payload.get("failure_desc") or message)
            if payload.get("code") is not None:
                code = str(payload["code"])
            if isinstance(payload.get("exit_code"), int):
                exit_code = payload["exit_code"]
            details = payload.get("details") or payload

    if exit_code is not None and exit_code in _EXIT_CODE_MAP:
        return error_for_exit_code(
            exit_code, message, code=code, http_status=status, details=details
        )

    if code:
        upper = code.upper()
        for prefixes, candidate in _ERROR_CODE_PREFIX_MAP:
            if any(upper.startswith(p) for p in prefixes):
                return candidate(
                    message,
                    code=code,
                    exit_code=candidate.exit_code,
                    http_status=status,
                    details=details,
                )

    exc_cls = _HTTP_STATUS_MAP.get(status, UreError)
    return exc_cls(
        message,
        code=code,
        exit_code=exc_cls.exit_code,
        http_status=status,
        details=details,
    )
