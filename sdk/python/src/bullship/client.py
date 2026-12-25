from __future__ import annotations

import base64
import hmac
import json
import logging
import random
import secrets
import socket
import threading
from http.client import HTTPConnection, HTTPSConnection
from typing import Any, Callable
from urllib.error import HTTPError
from urllib.parse import quote, urlsplit
from urllib.request import HTTPHandler, HTTPRedirectHandler, HTTPSHandler, Request, build_opener

from .cache import ValueCache
from .experiments import ExperimentReporter

_VERSION = "0.3.0"
_MAX_EVENT_BYTES = 16 << 20
_CLOSE_SECONDS = 2
_LOG = logging.getLogger("bullship")


class _NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class _Socket:
    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._socket: socket.socket | None = None
        self._closed = False

    def opened(self, connected: socket.socket) -> None:
        with self._lock:
            self._socket = connected
            if self._closed:
                raise OSError("bullship: client is closed")

    def close(self) -> None:
        with self._lock:
            self._closed = True
            if self._socket is None:
                return
            try:
                socket.socket.shutdown(self._socket, socket.SHUT_RDWR)
            except OSError:
                return


def _handlers(tracked: _Socket) -> tuple[HTTPHandler, HTTPSHandler]:
    class PlainConnection(HTTPConnection):
        def connect(self) -> None:
            super().connect()
            tracked.opened(self.sock)

    class SecureConnection(HTTPSConnection):
        def connect(self) -> None:
            super().connect()
            tracked.opened(self.sock)

    class PlainHandler(HTTPHandler):
        def http_open(self, req):
            return self.do_open(PlainConnection, req)

    class SecureHandler(HTTPSHandler):
        def https_open(self, req):
            return self.do_open(SecureConnection, req)

    return PlainHandler(), SecureHandler()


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
        experiments: bool = False,
        cache_file: str | None = None,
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
        self._identity = {
            "User-Agent": f"bullship-python/{_VERSION}",
            "X-Bullship-Instance": secrets.token_hex(8),
        }
        self._socket = _Socket()
        self._opener = build_opener(_NoRedirect, *_handlers(self._socket))
        self._reporter = (
            ExperimentReporter(
                build_opener(_NoRedirect),
                self._url,
                {**self._identity, "Authorization": f"Bearer {key}"},
                self._report,
            )
            if experiments
            else None
        )
        self._thread = threading.Thread(target=self._run, name="bullship-sdk", daemon=True)
        self._cache = None
        self._from_cache = False
        if cache_file:
            scope = json.dumps([self._url, env, json.loads(context_json)], sort_keys=True).encode()
            self._cache = ValueCache(cache_file, hmac.digest(key.encode(), scope, "sha256"), self._restore, self._report)
        self._thread.start()

    def _restore(self, values: dict[str, Any]) -> None:
        with self._lock:
            if not self._ready.is_set() and not self._closed.is_set():
                self._values = values
                self._from_cache = True
                self._ready.set()

    def ready(self, timeout: float | None = None) -> None:
        if not self._ready.wait(timeout):
            raise TimeoutError("bullship: not ready before timeout")
        if self._error is not None:
            raise self._error

    def is_enabled(self, key: str) -> bool:
        return self.get_value(key, False) is True

    def get_value(self, key: str, default: Any = None) -> Any:
        with self._lock:
            if self._reporter is not None:
                self._reporter.expose(key)
            return self._values.get(key, default)

    def track(self, metric: str, value: float = 1.0) -> None:
        if self._reporter is not None:
            self._reporter.track(metric, value)

    def close(self) -> None:
        if self._reporter is not None:
            self._reporter.stop()
        self._closed.set()
        self._socket.close()
        if threading.current_thread() is not self._thread:
            self._thread.join(timeout=_CLOSE_SECONDS)
        if self._cache is not None:
            self._cache.close()
        if self._reporter is not None:
            self._reporter.join()

    def _run(self) -> None:
        attempt = 0
        path = f"/api/environments/{quote(self._env, safe='')}/stream"
        while not self._closed.is_set():
            retry_after = 0.0
            try:
                req = Request(
                    self._url + path,
                    headers={
                        "Accept": "text/event-stream",
                        "Authorization": f"Bearer {self._key}",
                        "Bullship-Context": self._context_header,
                        **self._identity,
                        **({"Bullship-Experiments": "1"} if self._reporter else {}),
                    },
                )
                with self._opener.open(req, timeout=self._idle_timeout) as response:
                    event = ""
                    data: list[str] = []
                    size = 0
                    assignments: dict[str, Any] = {}
                    while not self._closed.is_set():
                        line = response.readline(_MAX_EVENT_BYTES - size + 1)
                        size += len(line)
                        if size > _MAX_EVENT_BYTES:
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
                                    self._from_cache = False
                                    if self._reporter is not None:
                                        self._reporter.assign(assignments)
                                    self._ready.set()
                                assignments = {}
                                if self._cache is not None:
                                    self._cache.save("\n".join(data))
                                attempt = 0
                            elif event == "experiments" and data:
                                assignments = json.loads("\n".join(data))
                            event, data, size = "", [], 0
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
                    with self._lock:
                        if self._from_cache:
                            self._values = {}
                        self._error = RuntimeError(f"bullship: stream returned {exc.code}")
                        self._ready.set()
                    return
                retry_after = self._retry_after(exc.headers.get("Retry-After"))
                self._report(exc)
            except Exception as exc:
                if self._closed.is_set():
                    return
                self._report(exc)
            if self._cache is not None:
                self._cache.first_attempt.set()
            if self._closed.wait(retry_after + random.uniform(0, min(self._reconnect_max, 2 ** min(attempt, 16)))):
                return
            attempt += 1

    def _retry_after(self, header: str | None) -> float:
        value = (header or "").strip()
        return min(int(value), self._reconnect_max) if value.isdecimal() and len(value) < 10 else 0.0

    def _report(self, error: Exception) -> None:
        if self._on_error is None:
            return
        try:
            self._on_error(error)
        except Exception:
            _LOG.exception("bullship: on_error callback failed")
