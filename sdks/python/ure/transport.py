"""Dual transports for URE: CLI JSON-IPC and HTTP REST v1."""

from __future__ import annotations

import http.client
import json
import os
import shutil
import subprocess
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Any, Protocol

from .errors import (
    UreError,
    UreValidationError,
    error_for_exit_code,
    error_for_http_response,
)


def _find_binary(name: str) -> str | None:
    if Path(name).is_file():
        # A bare "ure" would be looked up on PATH instead of being taken from this directory.
        return os.path.abspath(name)
    return shutil.which(name)


def resolve_binary_path(binary_path: str | os.PathLike[str] | None = None) -> str:
    """Resolve the `ure` executable from explicit path, env, local ./bin, or PATH."""
    if binary_path is not None:
        found = _find_binary(os.fspath(binary_path))
        if found:
            return found
        raise UreValidationError(f"Configured URE binary not found: {binary_path}")

    env_bin = os.environ.get("URE_BINARY")
    if env_bin:
        found = _find_binary(env_bin)
        if found:
            return found
        raise UreValidationError(f"URE_BINARY does not exist: {env_bin}")

    cwd = Path.cwd()
    for rel in (Path("bin") / "ure.exe", Path("bin") / "ure"):
        local = cwd / rel
        if local.is_file():
            return str(local)

    for name in ("ure.exe", "ure"):
        found = shutil.which(name)
        if found:
            return found

    raise UreValidationError(
        "Unable to locate the `ure` binary. Provide binary_path, set URE_BINARY, "
        "build ./bin/ure(.exe), or add `ure` to PATH."
    )


def resolve_api_token(
    storage: str | os.PathLike[str],
    api_token: str | None = None,
) -> str | None:
    """Resolve Bearer token from explicit arg, URE_API_TOKEN env var, or <storage>/api.token."""
    if api_token:
        return api_token.strip()
    env_token = os.environ.get("URE_API_TOKEN")
    if env_token:
        return env_token.strip()
    token_file = Path(storage) / "api.token"
    if token_file.is_file():
        token = token_file.read_text(encoding="utf-8").strip()
        if token:
            return token
    return None


def _parse_json_maybe(text: str) -> Any:
    stripped = text.strip()
    if not stripped:
        return {}
    return json.loads(stripped)


class Transport(Protocol):
    """Abstract transport interface implemented by CLI and HTTP transports."""

    mode: str

    def request_cli(self, args: list[str]) -> Any: ...

    def request_http(
        self,
        method: str,
        path: str,
        body: dict[str, Any] | None = None,
        *,
        auth: bool = True,
        query: dict[str, Any] | None = None,
    ) -> Any: ...

    def close(self) -> None: ...


class CliTransport:
    """Direct CLI JSON-IPC transport invoking `ure --storage <dir> --json ...`."""

    mode = "cli"

    def __init__(
        self,
        storage: str | os.PathLike[str] = "./.ure",
        *,
        binary_path: str | os.PathLike[str] | None = None,
        timeout: float | None = None,  # killing the engine mid-operation is worse than waiting
        env: dict[str, str] | None = None,
    ) -> None:
        self.storage = str(storage)
        self.binary_path = binary_path
        self._resolved_binary: str | None = None
        self.timeout = timeout
        self.env = env

    @property
    def binary(self) -> str:
        if self._resolved_binary is None:
            self._resolved_binary = resolve_binary_path(self.binary_path)
        return self._resolved_binary

    def request_cli(self, args: list[str]) -> Any:
        cmd = [self.binary, "--storage", self.storage, "--json", *args]
        proc_env = os.environ.copy()
        if self.env:
            proc_env.update(self.env)

        try:
            proc = subprocess.run(
                cmd,
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="replace",
                timeout=self.timeout,
                env=proc_env,
                check=False,
            )
        except subprocess.TimeoutExpired as exc:
            raise UreError(
                f"URE CLI command timed out after {self.timeout}s: {' '.join(args)}"
            ) from exc
        except OSError as exc:
            raise UreError(f"Failed to execute URE binary '{self.binary}': {exc}") from exc

        if proc.returncode != 0:
            payload: Any = None
            raw_err = proc.stderr.strip() or proc.stdout.strip()
            for candidate in (proc.stdout, proc.stderr):
                if candidate.strip().startswith("{"):
                    try:
                        payload = json.loads(candidate)
                        break
                    except json.JSONDecodeError:
                        pass
            message = raw_err or f"URE CLI exited with status {proc.returncode}"
            code: str | None = None
            details: Any = None
            if isinstance(payload, dict):
                err = payload.get("error")
                if isinstance(err, dict):
                    message = str(err.get("message") or message)
                    code = str(err["code"]) if err.get("code") is not None else None
                    details = err.get("details") or payload
                elif isinstance(err, str):
                    message = err
                    code = str(payload["code"]) if payload.get("code") is not None else None
                    details = payload.get("details")
                else:
                    message = str(payload.get("message") or payload.get("failure_desc") or message)
                    code = str(payload["code"]) if payload.get("code") is not None else None
                    details = payload
            raise error_for_exit_code(
                proc.returncode,
                message,
                code=code,
                details=details,
            )

        if not proc.stdout.strip():
            return {}
        try:
            return _parse_json_maybe(proc.stdout)
        except json.JSONDecodeError as exc:
            raise UreError(
                f"URE CLI returned invalid JSON for {' '.join(args)}: {proc.stdout[:200]}"
            ) from exc

    def request_http(
        self,
        method: str,
        path: str,
        body: dict[str, Any] | None = None,
        *,
        auth: bool = True,
        query: dict[str, Any] | None = None,
    ) -> Any:
        raise UreValidationError(
            f"HTTP call {method} {path} attempted on CLI transport."
        )

    def close(self) -> None:
        return None


class HttpTransport:
    """HTTP REST v1 transport authenticating via Bearer token."""

    mode = "http"

    def __init__(
        self,
        endpoint: str,
        *,
        storage: str | os.PathLike[str] = "./.ure",
        api_token: str | None = None,
        timeout: float | None = None,
    ) -> None:
        parsed = urllib.parse.urlparse(endpoint)
        if parsed.scheme not in ("http", "https") or not parsed.netloc:
            raise UreValidationError(
                f"Invalid URE endpoint URL (must be http:// or https://): {endpoint}"
            )
        self.endpoint = endpoint.rstrip("/")
        self.storage = str(storage)
        self._explicit_token = api_token
        self.timeout = timeout

    def _token(self) -> str | None:
        return resolve_api_token(self.storage, self._explicit_token)

    def request_cli(self, args: list[str]) -> Any:
        raise UreValidationError(
            f"CLI call {' '.join(args)} attempted on HTTP transport."
        )

    def request_http(
        self,
        method: str,
        path: str,
        body: dict[str, Any] | None = None,
        *,
        auth: bool = True,
        query: dict[str, Any] | None = None,
    ) -> Any:
        url = f"{self.endpoint}{path}"
        if query:
            filtered = {k: str(v) for k, v in query.items() if v is not None}
            if filtered:
                url = f"{url}?{urllib.parse.urlencode(filtered)}"

        headers: dict[str, str] = {"Accept": "application/json"}
        if auth:
            token = self._token()
            if token:
                headers["Authorization"] = f"Bearer {token}"

        data: bytes | None = None
        if body is not None:
            data = json.dumps(body).encode("utf-8")
            headers["Content-Type"] = "application/json"

        req = urllib.request.Request(url, data=data, headers=headers, method=method.upper())
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                raw = resp.read().decode("utf-8", errors="replace")
                return _parse_json_maybe(raw)
        except urllib.error.HTTPError as exc:
            raw = ""
            try:
                raw = exc.read().decode("utf-8", errors="replace")
            except (OSError, http.client.HTTPException):
                pass
            finally:
                exc.close()
            payload: Any = None
            if raw.strip().startswith("{"):
                try:
                    payload = json.loads(raw)
                except json.JSONDecodeError:
                    payload = None
            raise error_for_http_response(exc.code, payload, raw.strip()) from exc
        except urllib.error.URLError as exc:
            raise UreError(f"Failed to connect to URE daemon at {url}: {exc.reason}") from exc
        except TimeoutError as exc:
            raise UreError(f"URE request {method} {path} timed out after {self.timeout}s") from exc
        except (OSError, http.client.HTTPException) as exc:
            raise UreError(f"Connection to URE daemon at {url} failed: {exc!r}") from exc
        except json.JSONDecodeError as exc:
            raise UreError(f"URE daemon returned invalid JSON for {method} {path}") from exc

    def close(self) -> None:
        return None
