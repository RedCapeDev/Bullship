# Bullship Rust SDK

Async Rust client for server-evaluated feature flags.

```rust,no_run
use bullship_sdk::BullshipClient;
use serde_json::json;
use std::time::Duration;

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error + Send + Sync>> {
    let mut flags = BullshipClient::new(
        "http://bullship.flags.svc",
        "client-key",
        "production",
        json!({"userId": "42", "country": "PL"}),
    )?;
    flags.ready(Duration::from_secs(3)).await?;
    if flags.is_enabled("new-checkout").await {
        // ...
    }
    flags.close().await;
    Ok(())
}
```

`get_value(key)` returns a cloned JSON value. The last snapshot remains
available during reconnects; HTTP 401/403 permanently fails `ready`.
`BullshipClient::with_options` also sets the reconnect and idle limits.

With a server key, `Options::default().experiments(true)` records an exposure
when `is_enabled` or `get_value` reads a flag in a running experiment, and
`track(metric, value)` records a metric value. Pass `1.0` to count an event.
Call `close` to send the last events. It waits 5 seconds at most. A client that
is dropped without `close` can lose them.
