# Bullship Java SDK

Java 11+ client for server-evaluated feature flags.

```java
try (BullshipClient flags = new BullshipClient(
        "http://bullship.flags.svc", apiKey, "production",
        Map.of("userId", "42", "country", "PL"))) {
    flags.ready(Duration.ofSeconds(3));
    if (flags.isEnabled("new-checkout")) {
        // ...
    }
}
```

`ready(Duration)` waits for the first snapshot; `getValue(key, fallback)` reads
typed JSON values. Existing values remain available during reconnects. A 401/403
fails readiness permanently. `BullshipClient.builder(url, key, env)`
also sets the reconnect and idle limits. The SDK uses Java's HTTP client and Jackson.
