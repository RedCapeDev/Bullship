using System.Globalization;
using System.Text.Json;
using Bullship.Sdk;

BullshipClient? client = null;

async Task<object?> RunAsync(JsonElement c)
{
    switch (c.GetProperty("op").GetString())
    {
        case "new":
            client = new BullshipClient(
                c.GetProperty("url").GetString()!,
                c.GetProperty("key").GetString()!,
                c.GetProperty("env").GetString()!,
                c.GetProperty("context").Deserialize<Dictionary<string, object?>>(),
                TimeSpan.FromMilliseconds(c.GetProperty("reconnectMs").GetInt32()),
                TimeSpan.FromMilliseconds(c.GetProperty("idleMs").GetInt32()),
                experiments: c.GetProperty("experiments").GetBoolean());
            return null;
        case "ready":
            await client!.ReadyAsync(TimeSpan.FromMilliseconds(c.GetProperty("timeoutMs").GetInt32()));
            return null;
        case "enabled":
            return client!.IsEnabled(c.GetProperty("flag").GetString()!);
        case "value":
            return client!.GetValue(c.GetProperty("flag").GetString()!, c.GetProperty("fallback"));
        case "readMany":
            var flag = c.GetProperty("flag").GetString()!;
            var reads = c.GetProperty("count").GetInt32() / 8;
            await Task.WhenAll(Enumerable.Range(0, 8).Select(_ => Task.Run(() =>
            {
                for (var i = 0; i < reads; i++) client!.GetValue<JsonElement>(flag);
            })));
            return null;
        case "track":
            var metric = c.GetProperty("metric").GetString()!;
            var value = c.GetProperty("value");
            for (var i = c.GetProperty("count").GetInt32(); i > 0; i--)
            {
                if (value.ValueKind == JsonValueKind.Null) client!.Track(metric);
                else client!.Track(metric, value.ValueKind == JsonValueKind.String
                    ? double.Parse(value.GetString()!, CultureInfo.InvariantCulture)
                    : value.GetDouble());
            }
            return null;
        case "close":
            await client!.DisposeAsync();
            return null;
        default:
            throw new ArgumentException(c.ToString());
    }
}

while (Console.ReadLine() is { } line)
{
    using var command = JsonDocument.Parse(line);
    Dictionary<string, object?> answer;
    try
    {
        answer = new() { ["value"] = await RunAsync(command.RootElement) };
    }
    catch (Exception e)
    {
        answer = new() { ["error"] = e.Message };
    }
    Console.WriteLine(JsonSerializer.Serialize(answer));
}
