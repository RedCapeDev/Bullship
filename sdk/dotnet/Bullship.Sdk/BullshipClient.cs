using System.Net;
using System.Net.Http.Headers;
using System.Text;
using System.Text.Json;

namespace Bullship.Sdk;

public sealed class BullshipClient : IAsyncDisposable
{
    private const int MaxEventChars = 16 << 20;
    private readonly string _url;
    private readonly string _key;
    private readonly string _env;
    private readonly string _context;
    private readonly TimeSpan _reconnectMax;
    private readonly TimeSpan _idleTimeout;
    private readonly HttpClient _http;
    private readonly CancellationTokenSource _stop = new();
    private readonly Action<Exception>? _onError;
    private IReadOnlyDictionary<string, JsonElement> _values = new Dictionary<string, JsonElement>();
    private readonly TaskCompletionSource<bool> _ready = new(TaskCreationOptions.RunContinuationsAsynchronously);
    private readonly Task _worker;
    private Exception? _permanentError;
    private int _attempt;

    public BullshipClient(
        string url,
        string key,
        string env,
        IReadOnlyDictionary<string, object?>? context = null,
        TimeSpan? reconnectMax = null,
        TimeSpan? idleTimeout = null,
        Action<Exception>? onError = null)
    {
        if (string.IsNullOrWhiteSpace(url) || string.IsNullOrWhiteSpace(key) || string.IsNullOrWhiteSpace(env))
            throw new ArgumentException("url, key, and env are required");
        if (!Uri.TryCreate(url, UriKind.Absolute, out var parsedUrl)
            || parsedUrl.Scheme is not ("http" or "https"))
            throw new ArgumentException("url must be an absolute http(s) URL", nameof(url));
        if (!string.IsNullOrEmpty(parsedUrl.Query) || !string.IsNullOrEmpty(parsedUrl.Fragment))
            throw new ArgumentException("url must not include a query or fragment", nameof(url));
        _url = url.TrimEnd('/');
        _key = key;
        _env = env;
        var contextJson = Encoding.UTF8.GetBytes(JsonSerializer.Serialize(context ?? new Dictionary<string, object?>()));
        if (contextJson.Length > 8 << 10)
            throw new ArgumentException("context exceeds the 8 KiB limit", nameof(context));
        _context = Convert.ToBase64String(contextJson);
        _reconnectMax = reconnectMax is { } retry && retry > TimeSpan.Zero ? retry : TimeSpan.FromSeconds(30);
        _idleTimeout = idleTimeout is { } idle && idle > TimeSpan.Zero ? idle : TimeSpan.FromSeconds(50);
        _onError = onError;
        _http = new HttpClient(new HttpClientHandler { AllowAutoRedirect = false });
        _worker = RunAsync();
    }

    public async Task ReadyAsync(TimeSpan? timeout = null, CancellationToken cancellationToken = default)
    {
        if (timeout is { } duration)
            await _ready.Task.WaitAsync(duration, cancellationToken).ConfigureAwait(false);
        else
            await _ready.Task.WaitAsync(cancellationToken).ConfigureAwait(false);
        if (Volatile.Read(ref _permanentError) is { } error) throw error;
    }

    public bool IsEnabled(string key) =>
        Volatile.Read(ref _values).TryGetValue(key, out var value) && value.ValueKind == JsonValueKind.True;

    public T? GetValue<T>(string key, T? fallback = default) =>
        Volatile.Read(ref _values).TryGetValue(key, out var value) ? value.Deserialize<T>() : fallback;

    public async ValueTask DisposeAsync()
    {
        await _stop.CancelAsync().ConfigureAwait(false);
        try { await _worker.ConfigureAwait(false); }
        catch (OperationCanceledException) { }
        _http.Dispose();
        _stop.Dispose();
    }

    private async Task RunAsync()
    {
        var path = $"/api/environments/{Uri.EscapeDataString(_env)}/stream";
        while (!_stop.IsCancellationRequested)
        {
            try
            {
                using var request = new HttpRequestMessage(HttpMethod.Get, _url + path);
                request.Headers.Accept.Add(new MediaTypeWithQualityHeaderValue("text/event-stream"));
                request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", _key);
                request.Headers.TryAddWithoutValidation("Bullship-Context", _context);
                using var response = await _http.SendAsync(
                    request, HttpCompletionOption.ResponseHeadersRead, _stop.Token).ConfigureAwait(false);
                if (response.StatusCode is HttpStatusCode.Unauthorized or HttpStatusCode.Forbidden)
                {
                    Volatile.Write(ref _permanentError, new HttpRequestException($"bullship: stream returned {(int)response.StatusCode}"));
                    _ready.TrySetResult(true);
                    return;
                }
                if (response.IsSuccessStatusCode)
                {
                    await using var stream = await response.Content.ReadAsStreamAsync(_stop.Token).ConfigureAwait(false);
                    using var reader = new StreamReader(stream, Encoding.UTF8);
                    await ConsumeAsync(reader, _stop.Token).ConfigureAwait(false);
                }
            }
            catch (OperationCanceledException) when (_stop.IsCancellationRequested) { return; }
            catch (Exception ex) when (!_stop.IsCancellationRequested)
            {
                Report(ex);
            }

            var cap = Math.Min(_reconnectMax.TotalMilliseconds, 1000d * Math.Pow(2, Math.Min(_attempt++, 16)));
            await Task.Delay(TimeSpan.FromMilliseconds(Random.Shared.NextDouble() * cap), _stop.Token).ConfigureAwait(false);
        }

    }

    private void Report(Exception error)
    {
        if (_onError is null)
        {
            Console.Error.WriteLine($"Bullship stream reconnecting: {error.Message}");
            return;
        }
        try { _onError(error); }
        catch (Exception ex) { Console.Error.WriteLine($"Bullship onError callback failed: {ex.Message}"); }
    }

    private async Task ConsumeAsync(StreamReader reader, CancellationToken cancellationToken)
    {
        var eventName = "";
        var data = new StringBuilder();
        while (!cancellationToken.IsCancellationRequested)
        {
            using var timeout = CancellationTokenSource.CreateLinkedTokenSource(cancellationToken);
            timeout.CancelAfter(_idleTimeout);
            var line = await reader.ReadLineAsync(timeout.Token).ConfigureAwait(false);
            if (line is null) return;
            if (line.Length > MaxEventChars) throw new InvalidDataException("bullship: SSE line exceeds size limit");
            if (line.Length == 0)
            {
                if (eventName == "flags" && data.Length > 0)
                {
                    using var doc = JsonDocument.Parse(data.ToString());
                    if (doc.RootElement.ValueKind != JsonValueKind.Object)
                        throw new InvalidDataException("bullship: flags event must be a JSON object");
                    var next = doc.RootElement.EnumerateObject()
                        .ToDictionary(property => property.Name, property => property.Value.Clone());
                    Volatile.Write(ref _values, next);
                    _attempt = 0;
                    _ready.TrySetResult(true);
                }
                eventName = "";
                data.Clear();
            }
            else if (line.StartsWith("event:", StringComparison.Ordinal)) eventName = line[6..].Trim();
            else if (line.StartsWith("data:", StringComparison.Ordinal))
            {
                if (data.Length > 0) data.Append('\n');
                var part = line[5..];
                data.Append(part.StartsWith(' ') ? part[1..] : part);
                if (data.Length > MaxEventChars) throw new InvalidDataException("bullship: SSE event exceeds size limit");
            }
        }
    }
}
