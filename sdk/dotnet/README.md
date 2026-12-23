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
