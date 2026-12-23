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
}
