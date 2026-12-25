from __future__ import annotations

import hmac
import json
import tempfile
import threading
import time
from pathlib import Path
from typing import Callable


class ValueCache:
    def __init__(self, path: str, scope: bytes, restore: Callable, report: Callable):
        self._path = Path(path)
        self._scope = scope
        self._restore = restore
        self._report = report
        self._condition = threading.Condition()
        self._pending: str | None = None
        self._closed = False
        self.first_attempt = threading.Event()
        self._worker = threading.Thread(target=self._run, name="bullship-cache", daemon=True)
        self._worker.start()

    def save(self, data: str) -> None:
        with self._condition:
            self._pending = data
            self.first_attempt.set()
            self._condition.notify()

    def close(self) -> None:
        with self._condition:
            self._closed = True
            self.first_attempt.set()
            self._condition.notify()
        if threading.current_thread() is not self._worker:
            self._worker.join(timeout=2)

    def _run(self) -> None:
        self.first_attempt.wait(3)
        with self._condition:
            load = not self._closed and self._pending is None
        if load:
            try:
                self._load()
            except FileNotFoundError:
                pass
            except Exception as exc:
                self._report(exc)
        next_write = 0.0
        while True:
            with self._condition:
                self._condition.wait_for(lambda: self._closed or self._pending is not None)
                self._condition.wait_for(lambda: self._closed, timeout=next_write - time.monotonic())
                if self._pending is None:
                    return
                data, self._pending = self._pending, None
            try:
                self._write(data.encode())
            except Exception as exc:
                self._report(exc)
            next_write = time.monotonic() + 1

    def _load(self) -> None:
        with self._path.open("rb") as f:
            tag = f.read(32)
            data = f.read((16 << 20) + 1)
        if len(data) > 16 << 20 or len(tag) != 32:
            raise ValueError("bullship: invalid cache size")
        if hmac.compare_digest(tag, hmac.digest(self._scope, data, "sha256")):
            values = json.loads(data)
            if isinstance(values, dict):
                self._restore(values)

    def _write(self, data: bytes) -> None:
        f = tempfile.NamedTemporaryFile(dir=self._path.parent, delete=False)
        tmp = Path(f.name)
        try:
            with f:
                f.write(hmac.digest(self._scope, data, "sha256"))
                f.write(data)
            tmp.replace(self._path)
        finally:
            tmp.unlink(missing_ok=True)
