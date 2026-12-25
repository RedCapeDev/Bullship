import tempfile
import threading
import unittest
from contextlib import closing
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

from bullship import Client


class CacheTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.path = Path(directory.name) / "flags.json"
        self.status = 200
        self.requested = threading.Event()
        test = self

        class Handler(BaseHTTPRequestHandler):
            def do_GET(self):
                status = test.status
                self.send_response(status)
                self.send_header("Content-Type", "text/event-stream")
                self.end_headers()
                if status == 200:
                    self.wfile.write(b'event: flags\ndata: {"checkout":true}\n\n')
                test.requested.set()

            def log_message(self, *args):
                pass

        server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.addCleanup(server.server_close)
        thread = threading.Thread(target=server.serve_forever, args=(0.05,), daemon=True)
        thread.start()
        self.addCleanup(server.shutdown)
        self.url = f"http://127.0.0.1:{server.server_port}"
        self.options = dict(url=self.url, key="private-test-key", env="production",
                            context={"userId": "private-user-id"}, cache_file=str(self.path))

    def seed(self):
        with closing(Client(**self.options)) as client:
            client.ready(timeout=3)
            self.assertTrue(client.is_enabled("checkout"))
        self.assertTrue(self.path.is_file())
        self.status = 503

    def test_restart_after_transient_failure(self):
        self.seed()
        data = self.path.read_bytes()
        self.assertNotIn(b"private-test-key", data)
        self.assertNotIn(b"private-user-id", data)
        with closing(Client(**self.options)) as client:
            client.ready(timeout=4)
            self.assertTrue(client.is_enabled("checkout"))

    def test_auth_failure_does_not_restore_flags(self):
        self.seed()
        for self.status in (401, 403):
            with self.subTest(status=self.status), closing(Client(**self.options)) as client:
                with self.assertRaisesRegex(RuntimeError, str(self.status)):
                    client.ready(timeout=3)
                self.assertFalse(client.is_enabled("checkout"))

    def assert_no_fallback(self, **changes):
        self.requested.clear()
        with closing(Client(**(self.options | changes))) as client:
            self.assertTrue(self.requested.wait(3))
            with self.assertRaises(TimeoutError):
                client.ready(timeout=0.25)
            self.assertFalse(client.is_enabled("checkout"))

    def test_scope_must_match(self):
        self.seed()
        for change in (dict(url=self.url + "/other"), dict(key="another-key"),
                       dict(env="staging"), dict(context={"userId": "other"})):
            with self.subTest(change=change):
                self.assert_no_fallback(**change)

    def test_broken_record_does_not_make_client_ready(self):
        self.status = 503
        self.path.write_bytes(b'{"truncated":')
        self.assert_no_fallback()
