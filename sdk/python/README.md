# Bullship Python SDK

Python 3.10+ SDK for server-evaluated feature flags. It uses only the standard
library and keeps the last snapshot available while the server is unreachable.

```python
from bullship import Client

client = Client(
    url="http://bullship.flags.svc",
    key="client-key",
    env="production",
    context={"userId": "42", "country": "PL"},
)
client.ready(timeout=3)
if client.is_enabled("new-checkout"):
    ...
client.close()
```

`ready(timeout=None)` waits for the first snapshot; a timeout raises
`TimeoutError` without stopping reconnect attempts. `get_value(key, default)`
returns a typed JSON value or the supplied default. HTTP 401/403 permanently
reject readiness. `close()` is safe to call repeatedly.
