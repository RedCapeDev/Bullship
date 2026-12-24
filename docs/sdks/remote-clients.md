---
title: Python, Java, .NET, Rust, PHP and Ruby SDKs
description: Install and use the Bullship remote-evaluation SDKs for Python, Java, .NET, Rust, PHP and Ruby, with their limits.
---

# Python, Java, .NET, Rust, PHP and Ruby SDKs

## Shared behaviour of the remote-evaluation SDKs

The Python, Java, .NET, Rust, PHP and Ruby SDKs read `GET /api/environments/{env}/stream` and keep the latest `flags` event in memory. The server evaluates the flags for the context that you pass to the constructor. To evaluate for another context, create another client.

- Use a client key. A server key also works.
- The context is at most 8192 bytes of JSON. Each constructor rejects a larger one.
- A flag that is absent gives your fallback. `isEnabled` and its variants give true only for the JSON boolean `true`.
- None of these SDKs follows redirects, sends metrics or sends experiment events. None publishes a package from the repository's workflows.
- A 401 or 403 stops the client for good, also after it was ready. The values stay.
- One event is limited to about 16 MiB.

A comparison with Go and TypeScript is in [SDKs](index.md#differences-between-the-sdks).

## Python SDK

The package `bullship-sdk` 0.1.0 (import name `bullship`) needs Python 3.10 and only the standard library. Install it from a checkout:

```bash
pip install /path/to/bullship/sdk/python
```

```python
from bullship import Client

client = Client(
    url="http://bullship.flags.svc",
    key=client_key,
    env="production",
    context={"userId": "42", "country": "PL"},
)
client.ready(timeout=3)
if client.is_enabled("new-checkout"):
    show_new_checkout()
client.close()
```

All constructor arguments are keyword arguments.

| Argument | Type | Default | Meaning |
|---|---|---|---|
| `url` | `str` | required | `http` or `https` base URL without query or fragment |
| `key` | `str` | required | API key |
| `env` | `str` | required | environment key |
| `context` | `dict` or None | `{}` | context |
| `reconnect_max` | `float`, seconds | 30.0 | longest reconnect wait; at least 0.01 |
| `idle_timeout` | `float`, seconds | 50.0 | socket timeout for a silent stream; at least 0.1 |
| `on_error` | callable taking the exception, or None | None | called from the worker thread for retryable errors. It must not raise, or the worker stops |

The constructor raises `ValueError` for invalid arguments.

| Method | Behaviour |
|---|---|
| `ready(timeout: float \| None = None)` | waits for the first values. Raises `TimeoutError` after `timeout` seconds; the client keeps trying. Raises `RuntimeError` after a 401 or 403 |
| `is_enabled(key) -> bool` | boolean read |
| `get_value(key, default=None)` | value or `default` |
| `close()` | stops the worker. It can block until the server sends the next line, up to about 25 s. Safe to call more than once |

The client is thread safe. The worker is a daemon thread. The reconnect wait is random between 0 and min(`reconnect_max`, 2 to the power of the attempt) seconds.

## Java SDK

The artifact `io.bullship:bullship-sdk:0.1.0` needs Java 11 and depends on `jackson-databind`. Install it into your local Maven repository:

```bash
mvn --file /path/to/bullship/sdk/java/pom.xml install
```

```xml
<dependency>
  <groupId>io.bullship</groupId>
  <artifactId>bullship-sdk</artifactId>
  <version>0.1.0</version>
</dependency>
```

```java
try (BullshipClient flags = new BullshipClient(
        "http://bullship.flags.svc", apiKey, "production",
        Map.of("userId", "42", "country", "PL"))) {
    flags.ready(Duration.ofSeconds(3));
    if (flags.isEnabled("new-checkout")) {
        showNewCheckout();
    }
}
```

The class is `io.bullship.sdk.BullshipClient`.

| Constructor argument | Type | Default | Meaning |
|---|---|---|---|
| `url` | `String` | required | `http` or `https` URL without query or fragment |
| `key` | `String` | required | API key |
| `env` | `String` | required | environment key |
| `context` | `Map<String, ?>` | null means empty | context |
| `reconnectMax` | `Duration` | 30 s (four-argument constructor) | longest reconnect wait; at least 10 ms |

The constructor throws `IllegalArgumentException` for invalid arguments.

| Method | Behaviour |
|---|---|
| `void ready(Duration timeout)` | throws `IllegalStateException` on timeout (the client keeps trying), `IOException` after 401 or 403, `InterruptedException` |
| `boolean isEnabled(String flag)` | boolean read |
| `<T> T getValue(String flag, T fallback)` | value or `fallback`. Unchecked cast: a wrong `T` fails with `ClassCastException` where you use the value |
| `void close()` | stops the client, waits up to 2 s for the worker. Safe to call more than once |

The client is thread safe and uses daemon threads. The connect timeout is 10 s. A stream that is silent for 50 s is closed. The client logs retryable errors with `java.util.logging`. The attempt counter for the reconnect wait never resets.

## .NET SDK

The project `Bullship.Sdk` 0.1.0 targets `net8.0` and has no package dependencies. Reference it from a checkout:

```bash
dotnet add YourApp.csproj reference /path/to/bullship/sdk/dotnet/Bullship.Sdk/Bullship.Sdk.csproj
```

```csharp
using Bullship.Sdk;

await using var flags = new BullshipClient(
    "http://bullship.flags.svc", apiKey, "production",
    new Dictionary<string, object?> { ["userId"] = "42", ["country"] = "PL" });
await flags.ReadyAsync(TimeSpan.FromSeconds(3));
if (flags.IsEnabled("new-checkout"))
{
    ShowNewCheckout();
}
```

| Constructor argument | Type | Default | Meaning |
|---|---|---|---|
| `url` | `string` | required | absolute `http` or `https` URL without query or fragment |
| `key` | `string` | required | API key |
| `env` | `string` | required | environment key |
| `context` | `IReadOnlyDictionary<string, object?>?` | empty | context |
| `reconnectMax` | `TimeSpan?` | 30 s (also for 0 or less) | longest reconnect wait |
| `idleTimeout` | `TimeSpan?` | 50 s (also for 0 or less) | longest silence on a stream |
| `onError` | `Action<Exception>?` | writes to standard error | called for exceptions. A failed status other than 401 or 403 is not reported. It must not throw |

The constructor throws `ArgumentException` for invalid arguments.

| Method | Behaviour |
|---|---|
| `Task ReadyAsync(TimeSpan? timeout = null, CancellationToken cancellationToken = default)` | throws `TimeoutException` on timeout (the client keeps trying) and `HttpRequestException` after 401 or 403 |
| `bool IsEnabled(string key)` | boolean read |
| `T? GetValue<T>(string key, T? fallback = default)` | deserializes the value with `System.Text.Json`; a type mismatch throws `JsonException` |
| `ValueTask DisposeAsync()` | stops the client. Call it once; a second call throws `ObjectDisposedException` |

Reads are thread safe.

## Rust SDK

The crate `bullship-sdk` 0.1.0 (library `bullship_sdk`) is asynchronous and needs a Tokio runtime. Use it as a path dependency:

```toml
[dependencies]
bullship-sdk = { path = "../bullship/sdk/rust" }
serde_json = "1"
tokio = { version = "1", features = ["macros", "rt-multi-thread"] }
```

```rust
use bullship_sdk::BullshipClient;
use serde_json::json;
use std::time::Duration;

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error + Send + Sync>> {
    let key = std::env::var("BULLSHIP_API_KEY")?;
    let mut flags = BullshipClient::new(
        "http://bullship.flags.svc",
        &key,
        "production",
        json!({"userId": "42", "country": "PL"}),
    )?;
    flags.ready(Duration::from_secs(3)).await?;
    if flags.is_enabled("new-checkout").await {
        println!("new checkout");
    }
    flags.close().await;
    Ok(())
}
```

| Item | Behaviour |
|---|---|
| `BullshipClient::new(url: &str, key: &str, env: &str, context: Value) -> Result<Self, Box<dyn Error + Send + Sync>>` | all four arguments are required; `context` must be a JSON object. Call it inside a Tokio runtime |
| `async fn ready(&mut self, wait: Duration) -> Result<(), String>` | error on timeout (the client keeps trying) and after 401 or 403 |
| `async fn is_enabled(&self, key: &str) -> bool` | boolean read |
| `async fn get_value(&self, key: &str) -> Option<Value>` | a clone of the value, or `None` |
| `async fn close(self)` | stops the task and waits for it. Dropping the client also ends the task |

The Rust SDK has no options. Its reconnect wait is random below min(30 s, 1 s times 2 to the power of the attempt). Each request has a total limit of 60 s, which also applies to the stream. The client therefore ends and reopens the stream every 60 s and writes `Bullship stream read failed` to standard error. It has no separate idle check. It writes all errors to standard error.

## PHP SDK

The package `bullship/sdk` needs PHP 8.1 and no Composer dependencies. HTTPS needs the OpenSSL extension. Load the single source file from a checkout, or add the directory as a Composer path repository:

```php
require '/path/to/bullship/sdk/php/src/BullshipClient.php';
```

The PHP client has no background thread. `run()` blocks and reads the stream, so use it in a long-running worker process.

```php
use Bullship\Sdk\BullshipClient;

$flags = new BullshipClient(
    'http://bullship.flags.svc',
    getenv('BULLSHIP_API_KEY'),
    'production',
    ['userId' => '42', 'country' => 'PL'],
    function (array $values) use (&$flags): void {
        handleFlags($values);
    },
);
$flags->run();
```

| Constructor argument | Type | Default | Meaning |
|---|---|---|---|
| `url` | `string` | required | `http` or `https` base URL without query or fragment |
| `key` | `string` | required | API key |
| `env` | `string` | required | environment key |
| `context` | `array` | `[]` | context |
| `onChange` | callable taking the values array, or null | null | called for the first values and when they change. An exception from it drops the connection |
| `reconnectMax` | `float`, seconds | 30.0 | longest reconnect wait |

The constructor throws `InvalidArgumentException` for invalid arguments.

| Method | Behaviour |
|---|---|
| `run(): void` | reads the stream and reconnects until `close()`. Throws `RuntimeException` after 401 or 403 |
| `isEnabled(string $key): bool` | boolean read |
| `getValue(string $key, mixed $fallback = null): mixed` | value or `$fallback` |
| `close(): void` | makes `run()` return. Call it from `onChange` or a signal handler. It takes effect when the next line arrives, at most about 25 s later on a healthy stream |

The PHP client has no `ready` method. The first `onChange` call is the readiness signal. The client ends a stream that is silent for 55 s and uses a 10 s connect timeout. It writes retryable errors with `error_log`.

The PHP client reads the socket itself and does not decode chunked transfer encoding. It relies on the server, or the proxy in front of it, to send each event inside one chunk.

## Ruby SDK

The gem `bullship-sdk` 0.1.0 needs Ruby 3.1 and the `base64` library. Add it from a checkout. Ruby 3.4 and later need `base64` in your Gemfile.

```ruby
gem "bullship-sdk", path: "../bullship/sdk/ruby", require: "bullship"
gem "base64"
```

```ruby
require "bullship"

flags = Bullship::Client.new(
  url: "http://bullship.flags.svc",
  key: ENV.fetch("BULLSHIP_API_KEY"),
  env: "production",
  context: { userId: "42", country: "PL" }
)
flags.ready(timeout: 3)
show_new_checkout if flags.is_enabled?("new-checkout")
flags.close
```

The context keys are sent as written. Use the attribute names of your rules, for example `userId`.

| Keyword argument of `Bullship::Client.new` | Default | Meaning |
|---|---|---|
| `url:` | required | `http` or `https` base URL without query or fragment |
| `key:` | required | API key |
| `env:` | required | environment key |
| `context:` | `{}` | a Hash |
| `reconnect_max:` | 30 (seconds) | longest reconnect wait; at least 0.01 |
| `idle_timeout:` | 50 (seconds) | read timeout; at least 0.1 |
| `on_change:` | nil | called from the worker thread with the values Hash, for the first values and when they change. It must not raise |
| `on_error:` | writes a warning | called for retryable connection, timeout and JSON errors. It must not raise |

The constructor raises `ArgumentError` for invalid arguments.

| Method | Behaviour |
|---|---|
| `ready(timeout: nil)` | waits for the first values. Raises `Timeout::Error` on timeout (the client keeps trying) and `RuntimeError` after 401 or 403 |
| `is_enabled?(key)` | boolean read |
| `get_value(key, fallback = nil)` | value or `fallback`; keys are strings |
| `close` | kills the worker thread and waits up to 2 s |

Reads are thread safe. Known limits of the Ruby client:

- A host name that does not resolve, or a TLS error, ends the worker thread. The client does not reconnect after it, and `ready` without a timeout does not return. Check the `url` and use a timeout.
- A non-200 answer such as 404 or 503 is retried within 1 s each time, with no growing wait and no `on_error` call.
