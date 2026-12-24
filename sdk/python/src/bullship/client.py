from __future__ import annotations

import base64
import json
import logging
import random
import threading
import time
from http.client import HTTPException
from typing import Any, Callable
from urllib.error import HTTPError, URLError
from urllib.parse import quote, urlsplit
from urllib.request import HTTPRedirectHandler, Request, build_opener

_MAX_EVENT_BYTES = 16 << 20
_LOG = logging.getLogger("bullship")


class _NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class Client:
    """Threaded SSE client for remote-evaluation flag snapshots."""

    def __init__(
        self,
        *,
        url: str,
        key: str,
        env: str,
        context: dict[str, Any] | None = None,
        reconnect_max: float = 30.0,
        idle_timeout: float = 50.0,
        on_error: Callable[[Exception], None] | None = None,
    ):
        parsed_url = urlsplit(url)
        if (
            not key
            or not env
            or parsed_url.scheme not in ("http", "https")
            or not parsed_url.netloc
            or parsed_url.query
            or parsed_url.fragment
        ):
            raise ValueError("valid http(s) base url, key, and env are required")
        if context is not None and not isinstance(context, dict):
            raise ValueError("context must be a JSON object")
        context_json = json.dumps(
            context if context is not None else {},
            separators=(",", ":"),
            ensure_ascii=False,
        ).encode()
        if len(context_json) > 8 << 10:
            raise ValueError("context exceeds the 8 KiB limit")
        self._url = url.rstrip("/")
        self._key = key
        self._env = env
        self._context = context if context is not None else {}
        self._context_header = base64.b64encode(context_json).decode("ascii")
        self._reconnect_max = max(0.01, reconnect_max)
        self._idle_timeout = max(0.1, idle_timeout)
        self._on_error = on_error
        self._values: dict[str, Any] = {}
        self._lock = threading.Lock()
        self._ready = threading.Event()
        self._closed = threading.Event()
        self._error: Exception | None = None
        self._opener = build_opener(_NoRedirect)
        self._thread = threading.Thread(target=self._run, name="bullship-sdk", daemon=True)
        self._thread.start()

    def ready(self, timeout: float | None = None) -> None:
        if not self._ready.wait(timeout):
            raise TimeoutError("bullship: not ready before timeout")
        if self._error is not None:
            raise self._error

    def is_enabled(self, key: str) -> bool:
        return self.get_value(key, False) is True

    def get_value(self, key: str, default: Any = None) -> Any:
        with self._lock:
            return self._values.get(key, default)

    def close(self) -> None:
        self._closed.set()
        if threading.current_thread() is not self._thread:
            self._thread.join(timeout=self._idle_timeout + 1)

    def _run(self) -> None:
        attempt = 0
        path = f"/api/environments/{quote(self._env, safe='')}/stream"
        while not self._closed.is_set():
            try:
                req = Request(
                    self._url + path,
                    headers={
                        "Accept": "text/event-stream",
                        "Authorization": f"Bearer {self._key}",
                        "Bullship-Context": self._context_header,
                    },
                )
                with self._opener.open(req, timeout=self._idle_timeout) as response:
                    event = ""
                    data: list[str] = []
                    while not self._closed.is_set():
                        line = response.readline(_MAX_EVENT_BYTES + 1)
                        if len(line) > _MAX_EVENT_BYTES:
                            raise ValueError("bullship: SSE event exceeds size limit")
                        if not line:
                            break
                        line = line.decode("utf-8").rstrip("\r\n")
                        if not line:
                            if event == "flags" and data:
                                values = json.loads("\n".join(data))
                                if not isinstance(values, dict):
                                    raise ValueError("bullship: flags event must be a JSON object")
                                with self._lock:
                                    self._values = values
                                self._ready.set()
                                attempt = 0
                            event, data = "", []
                        elif line.startswith(":"):
                            continue
                        elif line.startswith("event:"):
                            event = line[6:].strip()
                        elif line.startswith("data:"):
                            data.append(line[5:].removeprefix(" "))
                if self._closed.is_set():
                    return
            except HTTPError as exc:
                exc.close()
                if exc.code in (401, 403):
                    self._error = RuntimeError(f"bullship: stream returned {exc.code}")
                    self._ready.set()
                    return
                self._report(exc)
            except (HTTPException, URLError, OSError, TimeoutError, ValueError, json.JSONDecodeError) as exc:
                self._report(exc)
            if self._closed.wait(random.uniform(0, min(self._reconnect_max, 2 ** min(attempt, 16)))):
                return
            attempt += 1

    def _report(self, error: Exception) -> None:
        if self._on_error is None:
            return
        try:
            self._on_error(error)
        except Exception:
            _LOG.exception("bullship: on_error callback failed")
