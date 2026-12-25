# Bullship .NET SDK

.NET 8+ client for server-evaluated feature flags.

```csharp
await using var flags = new BullshipClient(
    "http://bullship.flags.svc", apiKey, "production",
    new Dictionary<string, object?> { ["userId"] = "42", ["country"] = "PL" });
await flags.ReadyAsync(TimeSpan.FromSeconds(3));
if (flags.IsEnabled("new-checkout"))
{
    // ...
}
```

`GetValue<T>(key, fallback)` reads typed JSON values. The client preserves its
last snapshot during reconnects; a 401/403 rejects readiness. The package uses
`HttpClient` and `System.Text.Json`.

## Experiments

Pass `experiments: true` to take part in
[experiments](../../docs/guides/experiments.md). It needs a server key.

```csharp
await using var flags = new BullshipClient(
    "http://bullship.flags.svc", serverKey, "production",
    new Dictionary<string, object?> { ["userId"] = "42" },
    experiments: true);
await flags.ReadyAsync(TimeSpan.FromSeconds(3));
if (flags.IsEnabled("new-checkout"))
    flags.Track("purchase", 12.5);
```

Reading an assigned flag records an exposure. `Track(metric, value = 1)` records
a value for each running experiment that lists the metric. Events are sent every
10 s and on `DisposeAsync`, which takes at most 5 s.
