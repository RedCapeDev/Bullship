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
