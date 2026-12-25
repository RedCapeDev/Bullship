import json
import sys

from bullship import Client


class Driver:
    def new(self, c):
        self.client = Client(
            url=c["url"],
            key=c["key"],
            env=c["env"],
            context=c["context"],
            reconnect_max=c["reconnectMs"] / 1000,
            idle_timeout=c["idleMs"] / 1000,
            on_error=lambda error: print(repr(error), file=sys.stderr),
        )

    def ready(self, c):
        self.client.ready(timeout=c["timeoutMs"] / 1000)

    def enabled(self, c):
        return self.client.is_enabled(c["flag"])

    def value(self, c):
        return self.client.get_value(c["flag"], c["fallback"])

    def close(self, c):
        self.client.close()


driver = Driver()
for line in sys.stdin:
    command = json.loads(line)
    try:
        answer = {"value": getattr(driver, command["op"])(command)}
    except Exception as error:
        answer = {"error": repr(error)}
    print(json.dumps(answer), flush=True)
