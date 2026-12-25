from __future__ import annotations

import json
import secrets
import threading
import time
from typing import Any, Callable
from urllib.error import HTTPError
from urllib.request import OpenerDirector, Request

_PATH = "/api/experiment-events"
_INTERVAL_SECONDS = 10.0
_REQUEST_SECONDS = 10.0
_CLOSE_SECONDS = 5.0
_BATCH = 500
_MAX_QUEUED = 10_000
_MAX_SEEN = 10_000
_MAX_UNIT_BYTES = 128
_MAX_VALUE = 1e12
_MAX_BATCH_AGE_SECONDS = 30 * 60
_DROP_REPORT_SECONDS = 60.0


def _now_ms() -> int:
    return time.time_ns() // 1_000_000


class ExperimentReporter:
    def __init__(
        self,
        opener: OpenerDirector,
        url: str,
        headers: dict[str, str],
        report: Callable[[Exception], None],
    ):
        self._opener = opener
        self._url = url + _PATH
        self._headers = {**headers, "Content-Type": "application/json"}
        self._report = report
        self._changed = threading.Condition()
        self._assignments: dict[str, Any] = {}
        self._seen: dict[tuple[str, str], None] = {}
        self._exposures: list[dict[str, Any]] = []
        self._values: list[dict[str, Any]] = []
        self._dropped = 0
        self._drop_reported = float("-inf")
        self._deadline: float | None = None
        self._unsent: bytes | None = None
        self._unsent_since = 0.0
        self._thread = threading.Thread(target=self._run, name="bullship-experiments", daemon=True)
        self._thread.start()

    def assign(self, assignments: dict[str, Any]) -> None:
        kept = {a["experiment"] for a in assignments.values()}
        with self._changed:
            if any(a["experiment"] not in kept for a in self._assignments.values()):
                self._seen.clear()
            self._assignments = assignments

    def expose(self, flag: str) -> None:
        with self._changed:
            assignment = self._assignments.get(flag)
            if assignment is None or self._deadline is not None:
                return
            experiment, unit = assignment["experiment"], assignment["unit"]
            if (experiment, unit) in self._seen or not self._fits(unit):
                return
            if len(self._seen) >= _MAX_SEEN:
                del self._seen[next(iter(self._seen))]
            self._seen[(experiment, unit)] = None
            self._exposures.append(
                {"experiment": experiment, "unit": unit, "variant": assignment["variant"], "at": _now_ms()}
            )
            self._wake_when_full()

    def track(self, metric: str, value: float) -> None:
        value = float(value)
        if not abs(value) <= _MAX_VALUE:
            return
        with self._changed:
            if self._deadline is not None:
                return
            for assignment in self._assignments.values():
                unit = assignment["unit"]
                if metric not in assignment["metrics"] or not self._fits(unit):
                    continue
                self._values.append(
                    {
                        "experiment": assignment["experiment"],
                        "metric": metric,
                        "unit": unit,
                        "value": value,
                        "at": _now_ms(),
                    }
                )
                self._wake_when_full()

    def stop(self) -> None:
        with self._changed:
            if self._deadline is None:
                self._deadline = time.monotonic() + _CLOSE_SECONDS
                self._changed.notify_all()

    def join(self) -> None:
        if self._deadline is not None and threading.current_thread() is not self._thread:
            self._thread.join(timeout=max(0.0, self._deadline - time.monotonic()))

    def _fits(self, unit: str) -> bool:
        if len(unit.encode()) > _MAX_UNIT_BYTES:
            return False
        if len(self._exposures) + len(self._values) < _MAX_QUEUED:
            return True
        self._dropped += 1
        return False

    def _full(self) -> bool:
        return self._unsent is None and len(self._exposures) + len(self._values) >= _BATCH

    def _wake_when_full(self) -> None:
        if self._full():
            self._changed.notify_all()

    def _run(self) -> None:
        tick = time.monotonic() + _INTERVAL_SECONDS
        while True:
            with self._changed:
                self._changed.wait_for(
                    lambda: self._deadline is not None or self._full(),
                    timeout=max(0.0, tick - time.monotonic()),
                )
                last = self._deadline is not None
            if time.monotonic() >= tick:
                tick = time.monotonic() + _INTERVAL_SECONDS
            self._report_dropped()
            self._flush()
            if last:
                return

    def _report_dropped(self) -> None:
        with self._changed:
            dropped = self._dropped
            if dropped == 0 or time.monotonic() - self._drop_reported < _DROP_REPORT_SECONDS:
                return
            self._dropped = 0
            self._drop_reported = time.monotonic()
        self._report(RuntimeError(f"bullship: dropped {dropped} experiment events, because the queue is full"))

    def _flush(self) -> None:
        while self._take():
            timeout = _REQUEST_SECONDS
            if self._deadline is not None:
                timeout = min(timeout, self._deadline - time.monotonic())
                if timeout <= 0:
                    return
            error = self._post(timeout)
            permanent = isinstance(error, HTTPError) and 400 <= error.code < 500 and error.code not in (408, 429)
            if error is None or permanent or time.monotonic() - self._unsent_since > _MAX_BATCH_AGE_SECONDS:
                self._unsent = None
            if error is not None:
                self._report(error)
                return

    def _take(self) -> bool:
        if self._unsent is not None:
            return True
        with self._changed:
            exposures = self._exposures[:_BATCH]
            values = self._values[: _BATCH - len(exposures)]
            del self._exposures[: len(exposures)]
            del self._values[: len(values)]
        if not exposures and not values:
            return False
        batch = {"id": secrets.token_hex(16), "exposures": exposures, "values": values}
        self._unsent = json.dumps(batch, separators=(",", ":")).encode()
        self._unsent_since = time.monotonic()
        return True

    def _post(self, timeout: float) -> Exception | None:
        request = Request(self._url, data=self._unsent, headers=self._headers, method="POST")
        try:
            with self._opener.open(request, timeout=timeout):
                return None
        except HTTPError as error:
            error.close()
            return error
        except Exception as error:
            return error
