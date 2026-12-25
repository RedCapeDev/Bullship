using System.Net.Http.Headers;
using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace Bullship.Sdk;

internal sealed record Assignment(
    [property: JsonRequired] string Experiment,
    [property: JsonRequired] string Unit,
    [property: JsonRequired] int Variant,
    [property: JsonRequired] string[] Metrics);

internal sealed class ExperimentReporter
{
    private const int BatchSize = 500;
    private const int MaxQueued = 10_000;
    private const int MaxSeen = 10_000;
    private const int MaxUnitBytes = 128;
    private const double MaxValue = 1e12;
    private const long IntervalMs = 10_000;
    private const long DropReportMs = 60_000;
    private static readonly TimeSpan RequestLimit = TimeSpan.FromSeconds(10);
    private static readonly TimeSpan CloseLimit = TimeSpan.FromSeconds(5);
    private static readonly TimeSpan MaxBatchAge = TimeSpan.FromMinutes(30);
    public static readonly JsonSerializerOptions Json = new() { PropertyNamingPolicy = JsonNamingPolicy.CamelCase };

    private readonly HttpClient _http;
    private readonly string _url;
    private readonly string _key;
    private readonly string _userAgent;
    private readonly string _instance;
    private readonly Action<Exception> _report;
    private readonly object _gate = new();
    private readonly SemaphoreSlim _wake = new(0, 1);
    private readonly CancellationTokenSource _deadline = new();
    private readonly Queue<Exposure> _exposures = new();
    private readonly Queue<Measurement> _values = new();
    private readonly HashSet<(string, string)> _seen = [];
    private readonly Queue<(string, string)> _seenOrder = new();
    private readonly Task _worker;
    private HashSet<string> _running = [];
    private bool _closing;
    private int _dropped;
    private long? _dropReported;
    private byte[]? _unsent;
    private long _unsentSince;

    public ExperimentReporter(HttpClient http, string url, string key, string userAgent, string instance, Action<Exception> report)
    {
        _http = http;
        _url = url + "/api/experiment-events";
        _key = key;
        _userAgent = userAgent;
        _instance = instance;
        _report = report;
        _worker = RunAsync();
    }

    public void Assign(IReadOnlyDictionary<string, Assignment> assignments)
    {
        var running = assignments.Values.Select(assignment => assignment.Experiment).ToHashSet();
        lock (_gate)
        {
            if (!_running.IsSubsetOf(running))
            {
                _seen.Clear();
                _seenOrder.Clear();
            }
            _running = running;
        }
    }

    public void Expose(Assignment assignment)
    {
        var pair = (assignment.Experiment, assignment.Unit);
        lock (_gate)
        {
            if (_closing || !_running.Contains(assignment.Experiment) || _seen.Contains(pair) || !Fits(assignment.Unit)) return;
            if (_seen.Count >= MaxSeen) _seen.Remove(_seenOrder.Dequeue());
            _seen.Add(pair);
            _seenOrder.Enqueue(pair);
            _exposures.Enqueue(new Exposure(assignment.Experiment, assignment.Unit, assignment.Variant, Now()));
            WakeWhenFull();
        }
    }

    public void Track(string metric, double value, IEnumerable<Assignment> assignments)
    {
        if (!(Math.Abs(value) <= MaxValue)) return;
        lock (_gate)
        {
            if (_closing) return;
            foreach (var assignment in assignments)
            {
                if (!assignment.Metrics.Contains(metric) || !Fits(assignment.Unit)) continue;
                _values.Enqueue(new Measurement(assignment.Experiment, metric, assignment.Unit, value, Now()));
                WakeWhenFull();
            }
        }
    }

    public Task StopAsync()
    {
        lock (_gate)
        {
            if (!_closing)
            {
                _closing = true;
                _deadline.CancelAfter(CloseLimit);
                Wake();
            }
        }
        return _worker;
    }

    private static long Now() => DateTimeOffset.UtcNow.ToUnixTimeMilliseconds();

    private bool Fits(string unit)
    {
        if (Encoding.UTF8.GetByteCount(unit) > MaxUnitBytes) return false;
        if (_exposures.Count + _values.Count < MaxQueued) return true;
        _dropped++;
        return false;
    }

    private bool Full() => _unsent is null && _exposures.Count + _values.Count >= BatchSize;

    private void WakeWhenFull()
    {
        if (Full()) Wake();
    }

    private void Wake()
    {
        if (_wake.CurrentCount == 0) _wake.Release();
    }

    private async Task RunAsync()
    {
        var tick = Environment.TickCount64 + IntervalMs;
        while (true)
        {
            var remaining = tick - Environment.TickCount64;
            bool last, full;
            lock (_gate) (last, full) = (_closing, Full());
            if (!last && !full && remaining > 0)
            {
                await _wake.WaitAsync(TimeSpan.FromMilliseconds(remaining)).ConfigureAwait(false);
                continue;
            }
            if (remaining <= 0) tick = Environment.TickCount64 + IntervalMs;
            ReportDropped();
            await FlushAsync().ConfigureAwait(false);
            if (last) return;
        }
    }

    private void ReportDropped()
    {
        int dropped;
        lock (_gate)
        {
            if (_dropped == 0 || Environment.TickCount64 - _dropReported < DropReportMs) return;
            dropped = _dropped;
            _dropped = 0;
            _dropReported = Environment.TickCount64;
        }
        _report(new InvalidOperationException($"bullship: dropped {dropped} experiment events, because the queue is full"));
    }

    private async Task FlushAsync()
    {
        while (!_deadline.IsCancellationRequested && Take() is { } body)
        {
            var (error, permanent) = await PostAsync(body).ConfigureAwait(false);
            if (error is null || permanent || Environment.TickCount64 - _unsentSince > MaxBatchAge.TotalMilliseconds)
                _unsent = null;
            if (error is null) continue;
            _report(error);
            return;
        }
    }

    private byte[]? Take()
    {
        if (_unsent is not null) return _unsent;
        var exposures = new List<Exposure>();
        var values = new List<Measurement>();
        lock (_gate)
        {
            while (exposures.Count < BatchSize && _exposures.TryDequeue(out var exposure)) exposures.Add(exposure);
            while (exposures.Count + values.Count < BatchSize && _values.TryDequeue(out var value)) values.Add(value);
        }
        if (exposures.Count + values.Count == 0) return null;
        var id = Convert.ToHexString(RandomNumberGenerator.GetBytes(16)).ToLowerInvariant();
        _unsentSince = Environment.TickCount64;
        return _unsent = JsonSerializer.SerializeToUtf8Bytes(new Batch(id, exposures, values), Json);
    }

    private async Task<(Exception? Error, bool Permanent)> PostAsync(byte[] body)
    {
        using var limit = CancellationTokenSource.CreateLinkedTokenSource(_deadline.Token);
        limit.CancelAfter(RequestLimit);
        try
        {
            using var request = new HttpRequestMessage(HttpMethod.Post, _url) { Content = new ByteArrayContent(body) };
            request.Content.Headers.ContentType = new MediaTypeHeaderValue("application/json");
            request.Headers.Authorization = new AuthenticationHeaderValue("Bearer", _key);
            request.Headers.TryAddWithoutValidation("User-Agent", _userAgent);
            request.Headers.TryAddWithoutValidation("X-Bullship-Instance", _instance);
            using var response = await _http.SendAsync(request, HttpCompletionOption.ResponseHeadersRead, limit.Token).ConfigureAwait(false);
            if (response.IsSuccessStatusCode) return (null, false);
            var status = (int)response.StatusCode;
            return (new HttpRequestException($"bullship: experiment events returned {status}"),
                status is >= 400 and < 500 and not (408 or 429));
        }
        catch (Exception error)
        {
            return (error, false);
        }
    }

    private sealed record Exposure(string Experiment, string Unit, int Variant, long At);

    private sealed record Measurement(string Experiment, string Metric, string Unit, double Value, long At);

    private sealed record Batch(string Id, List<Exposure> Exposures, List<Measurement> Values);
}
