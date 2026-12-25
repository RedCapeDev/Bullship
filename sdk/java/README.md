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

## Experiments

`BullshipClient.builder(url, key, env).experiments(true)` reports experiment
events and needs a server key. Reading an assigned flag records an exposure.
`track("purchase")` or `track("purchase", 12.5)` records a metric value. Events
are sent every 10 seconds and on `close`, which takes at most 5 seconds. A batch
that the server cannot take is retried for up to 30 minutes.
