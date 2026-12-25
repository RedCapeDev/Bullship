using System.Globalization;
using System.Net;
using System.Net.Http.Headers;
using System.Security.Cryptography;
using System.Text;
using System.Text.Json;

namespace Bullship.Sdk;

public sealed class BullshipClient : IAsyncDisposable
{
    private const string Version = "0.2.0";
    private const int MaxEventBytes = 16 << 20;
    private static readonly TimeSpan CloseLimit = TimeSpan.FromSeconds(5);
    private static readonly IReadOnlyDictionary<string, Assignment> NoAssignments = new Dictionary<string, Assignment>();
    private readonly string _url;
    private readonly string _key;
    private readonly string _env;
    private readonly string _context;
    private readonly string _instance = Convert.ToHexString(RandomNumberGenerator.GetBytes(8)).ToLowerInvariant();
    private readonly TimeSpan _reconnectMax;
    private readonly TimeSpan _idleTimeout;
    private readonly HttpClient _http;
    private readonly CancellationTokenSource _stop = new();
    private readonly Action<Exception>? _onError;
    private readonly ExperimentReporter? _reporter;
    private readonly AsyncLocal<bool> _inCallback = new();
    private Snapshot _snapshot = new(new Dictionary<string, JsonElement>(), NoAssignments);
    private readonly TaskCompletionSource<bool> _ready = new(TaskCreationOptions.RunContinuationsAsynchronously);
    private readonly Task _worker;
    private Exception? _permanentError;
    private int _attempt;
    private TimeSpan _retryAfter;
    private int _disposed;

    public BullshipClient(
        string url,
        string key,
        string env,
        IReadOnlyDictionary<string, object?>? context = null,
        TimeSpan? reconnectMax = null,
        TimeSpan? idleTimeout = null,
        Action<Exception>? onError = null,
        bool experiments = false)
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
        _http = new HttpClient(new HttpClientHandler { AllowAutoRedirect = false }) { Timeout = Timeout.InfiniteTimeSpan };
        if (experiments)
            _reporter = new ExperimentReporter(_http, _url, _key, "bullship-dotnet/" + Version, _instance, Report);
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
        TryRead(key, out var value) && value.ValueKind == JsonValueKind.True;

    public T? GetValue<T>(string key, T? fallback = default) =>
        TryRead(key, out var value) ? value.Deserialize<T>() : fallback;

    public void Track(string metric, double value = 1) =>
        _reporter?.Track(metric, value, Volatile.Read(ref _snapshot).Assignments.Values);

    public async ValueTask DisposeAsync()
    {
        if (Interlocked.Exchange(ref _disposed, 1) == 1) return;
        var sent = _reporter?.StopAsync() ?? Task.CompletedTask;
        await _stop.CancelAsync().ConfigureAwait(false);
        var released = ReleaseAsync(sent);
        if (_inCallback.Value) return;
        try { await released.WaitAsync(CloseLimit).ConfigureAwait(false); }
        catch (TimeoutException error) { Report(error); }
    }

    private async Task ReleaseAsync(Task sent)
    {
        try { await Task.WhenAll(_worker, sent).ConfigureAwait(false); }
        catch (OperationCanceledException) { }
        _http.Dispose();
        _stop.Dispose();
    }

    private bool TryRead(string key, out JsonElement value)
    {
        var snapshot = Volatile.Read(ref _snapshot);
        if (_reporter is not null && snapshot.Assignments.TryGetValue(key, out var assignment))
            _reporter.Expose(assignment);
        return snapshot.Values.TryGetValue(key, out value);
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
                request.Headers.TryAddWithoutValidation("User-Agent", "bullship-dotnet/" + Version);
                request.Headers.TryAddWithoutValidation("X-Bullship-Instance", _instance);
                if (_reporter is not null) request.Headers.TryAddWithoutValidation("Bullship-Experiments", "1");
                using var response = await WithinIdleTimeoutAsync(
                    token => _http.SendAsync(request, HttpCompletionOption.ResponseHeadersRead, token),
                    _stop.Token).ConfigureAwait(false);
                if (response.StatusCode is HttpStatusCode.Unauthorized or HttpStatusCode.Forbidden)
                {
                    Volatile.Write(ref _permanentError, new HttpRequestException($"bullship: stream returned {(int)response.StatusCode}"));
                    _ready.TrySetResult(true);
                    return;
                }
                if (!response.IsSuccessStatusCode)
                {
                    _retryAfter = RetryAfter(response);
                    throw new HttpRequestException($"bullship: stream returned {(int)response.StatusCode}");
                }
                await using var stream = await response.Content.ReadAsStreamAsync(_stop.Token).ConfigureAwait(false);
                await ConsumeAsync(stream, _stop.Token).ConfigureAwait(false);
            }
            catch when (_stop.IsCancellationRequested) { return; }
            catch (Exception ex)
            {
                Report(ex);
            }

            var cap = Math.Min(_reconnectMax.TotalMilliseconds, 1000d * Math.Pow(2, Math.Min(_attempt++, 16)));
            var wait = _retryAfter + TimeSpan.FromMilliseconds(Random.Shared.NextDouble() * cap);
            _retryAfter = TimeSpan.Zero;
            await Task.Delay(wait, _stop.Token).ConfigureAwait(false);
        }

    }

    private void Report(Exception error)
    {
        if (_onError is null)
        {
            Console.Error.WriteLine($"Bullship: {error.Message}");
            return;
        }
        _inCallback.Value = true;
        try { _onError(error); }
        catch (Exception ex) { Console.Error.WriteLine($"Bullship onError callback failed: {ex.Message}"); }
        finally { _inCallback.Value = false; }
    }

    private async Task ConsumeAsync(Stream stream, CancellationToken cancellationToken)
    {
        var eventName = "";
        var data = new StringBuilder();
        var chunk = new byte[64 << 10];
        using var line = new MemoryStream();
        var size = 0;
        var staged = NoAssignments;
        while (true)
        {
            var count = await WithinIdleTimeoutAsync(
                token => stream.ReadAsync(chunk, token).AsTask(), cancellationToken).ConfigureAwait(false);
            if (count == 0) return;
            size += count;
            var start = 0;
            for (int end; (end = Array.IndexOf(chunk, (byte)'\n', start, count - start)) >= 0; start = end + 1)
            {
                line.Write(chunk, start, end - start);
                var rest = count - end - 1;
                CheckSize(size - rest);
                var text = Encoding.UTF8.GetString(line.GetBuffer(), 0, (int)line.Length);
                line.SetLength(0);
                if (text.EndsWith('\r')) text = text[..^1];
                if (text.Length == 0)
                {
                    if (eventName == "flags" && data.Length > 0)
                    {
                        Apply(data.ToString(), staged);
                        staged = NoAssignments;
                    }
                    else if (eventName == "experiments" && data.Length > 0 && _reporter is not null)
                        staged = ParseAssignments(data.ToString());
                    eventName = "";
                    data.Clear();
                    size = rest;
                }
                else if (text.StartsWith("event:", StringComparison.Ordinal)) eventName = text[6..].Trim();
                else if (text.StartsWith("data:", StringComparison.Ordinal))
                {
                    if (data.Length > 0) data.Append('\n');
                    data.Append(text.AsSpan(text.StartsWith("data: ", StringComparison.Ordinal) ? 6 : 5));
                }
            }
            line.Write(chunk, start, count - start);
            CheckSize(size);
        }
    }

    private async Task<T> WithinIdleTimeoutAsync<T>(Func<CancellationToken, Task<T>> read, CancellationToken cancellationToken)
    {
        using var timeout = CancellationTokenSource.CreateLinkedTokenSource(cancellationToken);
        timeout.CancelAfter(_idleTimeout);
        try { return await read(timeout.Token).ConfigureAwait(false); }
        catch (OperationCanceledException) when (!cancellationToken.IsCancellationRequested)
        {
            throw new TimeoutException($"bullship: the server sent nothing for {_idleTimeout.TotalSeconds} s");
        }
    }

    private static void CheckSize(int size)
    {
        if (size > MaxEventBytes) throw new InvalidDataException("bullship: SSE event exceeds size limit");
    }

    private static IReadOnlyDictionary<string, Assignment> ParseAssignments(string json)
    {
        var assignments = JsonSerializer.Deserialize<Dictionary<string, Assignment>>(json, ExperimentReporter.Json);
        if (assignments is null || assignments.Values.Any(a => a?.Experiment is null || a.Unit is null || a.Metrics is null))
            throw new InvalidDataException("bullship: experiments event must map flags to assignments");
        return assignments;
    }

    private void Apply(string json, IReadOnlyDictionary<string, Assignment> assignments)
    {
        using var doc = JsonDocument.Parse(json);
        if (doc.RootElement.ValueKind != JsonValueKind.Object)
            throw new InvalidDataException("bullship: flags event must be a JSON object");
        var next = doc.RootElement.EnumerateObject()
            .ToDictionary(property => property.Name, property => property.Value.Clone());
        _reporter?.Assign(assignments);
        Volatile.Write(ref _snapshot, new Snapshot(next, assignments));
        _attempt = 0;
        _ready.TrySetResult(true);
    }

    private TimeSpan RetryAfter(HttpResponseMessage response)
    {
        if (!response.Headers.TryGetValues("Retry-After", out var header)
            || !uint.TryParse(header.First(), NumberStyles.None, CultureInfo.InvariantCulture, out var seconds)) return TimeSpan.Zero;
        var wait = TimeSpan.FromSeconds(seconds);
        return wait < _reconnectMax ? wait : _reconnectMax;
    }

    private sealed record Snapshot(
        IReadOnlyDictionary<string, JsonElement> Values,
        IReadOnlyDictionary<string, Assignment> Assignments);
}
