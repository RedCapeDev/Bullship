using System.Net;
using System.Net.Sockets;
using System.Text;
using Bullship.Sdk;
using Xunit;

namespace Bullship.Sdk.Tests;

public class BullshipClientTests
{
    [Fact]
    public async Task ReceivesSnapshotWithContextAndTypedValues()
    {
        var listener = new TcpListener(IPAddress.Loopback, 0);
        listener.Start();
        var port = ((IPEndPoint)listener.LocalEndpoint).Port;
        var server = Task.Run(async () =>
        {
            using var socket = await listener.AcceptTcpClientAsync();
            using var stream = socket.GetStream();
            var request = new List<byte>();
            var tail = new Queue<byte>(4);
            while (tail.Count < 4 || !tail.SequenceEqual(new byte[] { 13, 10, 13, 10 }))
            {
                var next = new byte[1];
                await stream.ReadExactlyAsync(next.AsMemory());
                request.Add(next[0]);
                tail.Enqueue(next[0]);
                if (tail.Count > 4) tail.Dequeue();
            }
            var headers = Encoding.ASCII.GetString(request.ToArray());
            Assert.Contains("Authorization: Bearer test-key", headers, StringComparison.OrdinalIgnoreCase);
            Assert.Contains(Convert.ToBase64String(Encoding.UTF8.GetBytes("{\"userId\":\"42\"}")), headers);
            var response = "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\nevent: flags\ndata: {\"checkout\":true,\"count\":3}\n\n";
            await stream.WriteAsync(Encoding.UTF8.GetBytes(response));
            await stream.FlushAsync();
            await Task.Delay(100);
        });

        await using var client = new BullshipClient(
            $"http://127.0.0.1:{port}", "test-key", "prod",
            new Dictionary<string, object?> { ["userId"] = "42" },
            TimeSpan.FromMilliseconds(20), TimeSpan.FromMilliseconds(200));
        await client.ReadyAsync(TimeSpan.FromSeconds(2));
        Assert.True(client.IsEnabled("checkout"));
        Assert.Equal(3, client.GetValue("count", 0));
        Assert.Equal("fallback", client.GetValue("missing", "fallback"));
        listener.Stop();
        await server;
    }

    private const string StreamHead = "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n";

    private static async Task<bool> ReachesConnectionsAsync(string response, int expected, TimeSpan limit)
    {
        var listener = new TcpListener(IPAddress.Loopback, 0);
        listener.Start();
        var port = ((IPEndPoint)listener.LocalEndpoint).Port;
        await using var client = new BullshipClient($"http://127.0.0.1:{port}", "test-key", "prod", onError: _ => { });
        using var deadline = new CancellationTokenSource(limit);
        try
        {
            for (var connection = 0; connection < expected; connection++)
            {
                using var socket = await listener.AcceptTcpClientAsync(deadline.Token);
                using var reader = new StreamReader(socket.GetStream());
                while (await reader.ReadLineAsync(deadline.Token) is { Length: > 0 }) { }
                await socket.GetStream().WriteAsync(Encoding.UTF8.GetBytes(response), deadline.Token);
            }
            return true;
        }
        catch (OperationCanceledException) { return false; }
        finally { listener.Stop(); }
    }

    [Fact]
    public async Task StartsTheBackoffAgainAfterEachSnapshot()
    {
        var response = StreamHead + "event: flags\ndata: {}\n\nevent: flags\ndata: {\n\n";
        Assert.True(await ReachesConnectionsAsync(response, 8, TimeSpan.FromSeconds(8)));
    }

    [Fact]
    public async Task BacksOffWhenAStreamEndsWithoutASnapshot()
    {
        Assert.False(await ReachesConnectionsAsync(StreamHead, 10, TimeSpan.FromSeconds(7)));
    }

    [Fact]
    public async Task KeepsReconnectingWhenTheErrorCallbackThrows()
    {
        using var calls = new SemaphoreSlim(0);
        await using var client = new BullshipClient("http://127.0.0.1:1", "test-key", "prod",
            reconnectMax: TimeSpan.FromMilliseconds(10),
            onError: _ => { calls.Release(); throw new InvalidOperationException("callback failed"); });
        Assert.True(await calls.WaitAsync(TimeSpan.FromSeconds(5)));
        Assert.True(await calls.WaitAsync(TimeSpan.FromSeconds(5)));
    }

    [Fact]
    public async Task ClosesFromTheErrorCallbackWithoutDeadlock()
    {
        using var closed = new SemaphoreSlim(0);
        BullshipClient? client = null;
        client = new BullshipClient("http://127.0.0.1:1", "test-key", "prod",
            reconnectMax: TimeSpan.FromMilliseconds(10),
            onError: _ =>
            {
                if (Volatile.Read(ref client) is not { } running) return;
                running.DisposeAsync().AsTask().GetAwaiter().GetResult();
                closed.Release();
            },
            experiments: true);
        Assert.True(await closed.WaitAsync(TimeSpan.FromSeconds(4)));
    }

    [Fact]
    public async Task ClosesQuietlyWhileABrokenEventArrives()
    {
        var response = Encoding.UTF8.GetBytes(StreamHead + "event: flags\ndata: {\"a\":[" + string.Concat(Enumerable.Repeat("0,", 400_000)) + "\n\n");
        var listener = new TcpListener(IPAddress.Loopback, 0);
        listener.Start();
        var port = ((IPEndPoint)listener.LocalEndpoint).Port;
        for (var round = 0; round < 40; round++)
        {
            var client = new BullshipClient($"http://127.0.0.1:{port}", "test-key", "prod", onError: _ => { });
            using var socket = await listener.AcceptTcpClientAsync();
            using var reader = new StreamReader(socket.GetStream());
            while (await reader.ReadLineAsync() is { Length: > 0 }) { }
            await socket.GetStream().WriteAsync(response);
            await Task.Delay(round / 4);
            await client.DisposeAsync();
        }
        listener.Stop();
    }
}
