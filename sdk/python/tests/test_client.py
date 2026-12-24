import base64
import json
import queue
import threading
import unittest
from http.client import BadStatusLine
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from bullship import Client


class ClientTest(unittest.TestCase):
    def test_receives_snapshot_and_sends_context_in_header(self):
        requests = []

        class Handler(BaseHTTPRequestHandler):
            def do_GET(self):
                requests.append(self)
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.end_headers()
                self.wfile.write(b"event: flags\ndata: {\"checkout\":true,\"count\":3}\n\n")
                self.wfile.flush()

            def log_message(self, *_):
                pass

        server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        client = Client(
            url=f"http://127.0.0.1:{server.server_port}",
            key="test-key",
            env="prod",
            context={"userId": "42"},
            reconnect_max=0.01,
            idle_timeout=0.2,
        )
        try:
            client.ready(timeout=2)
            self.assertTrue(client.is_enabled("checkout"))
            self.assertEqual(client.get_value("count", 0), 3)
            self.assertEqual(client.get_value("missing", "fallback"), "fallback")
            req = requests[0]
            self.assertEqual(req.path, "/api/environments/prod/stream")
            self.assertEqual(req.headers["Authorization"], "Bearer test-key")
            self.assertEqual(
                json.loads(base64.b64decode(req.headers["Bullship-Context"])),
                {"userId": "42"},
            )
        finally:
            client.close()
            server.shutdown()
            server.server_close()

    def test_worker_survives_an_invalid_http_response_and_a_failing_callback(self):
        class Handler(BaseHTTPRequestHandler):
            def do_GET(self):
                self.wfile.write(b"not http\r\n\r\n")

            def log_message(self, *_):
                pass

        server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        errors = queue.Queue()

        def on_error(error):
            errors.put(error)
            raise RuntimeError("callback failed")

        client = Client(
            url=f"http://127.0.0.1:{server.server_port}",
            key="test-key",
            env="prod",
            reconnect_max=0.01,
            on_error=on_error,
        )
        try:
            with self.assertLogs("bullship", "ERROR"):
                for _ in range(2):
                    self.assertIsInstance(errors.get(timeout=2), BadStatusLine)
        finally:
            client.close()
            server.shutdown()
            server.server_close()


if __name__ == "__main__":
    unittest.main()
