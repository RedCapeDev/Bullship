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
                TimeSpan.FromMilliseconds(c.GetProperty("idleMs").GetInt32()));
            return null;
        case "ready":
            await client!.ReadyAsync(TimeSpan.FromMilliseconds(c.GetProperty("timeoutMs").GetInt32()));
            return null;
        case "enabled":
            return client!.IsEnabled(c.GetProperty("flag").GetString()!);
        case "value":
            return client!.GetValue(c.GetProperty("flag").GetString()!, c.GetProperty("fallback"));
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
