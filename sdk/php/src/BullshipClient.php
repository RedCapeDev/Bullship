<?php

declare(strict_types=1);

namespace Bullship\Sdk;

use RuntimeException;
use Throwable;

final class BullshipClient
{
    private const VERSION = '0.2.0';
    private const MAX_EVENT_BYTES = 16 << 20;
    private const MAX_HEAD_BYTES = 64 << 10;

    private array $snapshot = [[], []];
    private bool $closed = false;
    private bool $running = false;
    private bool $received = false;
    private int $attempt = 0;
    private int $retryAfter = 0;
    private readonly string $instance;
    private readonly ?ExperimentReporter $reporter;

    /**
     * @param array<string, mixed> $context
     * @param null|callable(array<string, mixed>): void $onChange
     */
    public function __construct(
        private readonly string $url,
        private readonly string $key,
        private readonly string $env,
        private readonly array $context = [],
        private readonly mixed $onChange = null,
        private readonly float $reconnectMax = 30.0,
        private readonly float $idleTimeout = 50.0,
        bool $experiments = false,
    ) {
        $parts = parse_url($url);
        if (!is_array($parts) || !isset($parts['scheme'], $parts['host'])
            || !in_array(strtolower($parts['scheme']), ['http', 'https'], true)
            || isset($parts['query']) || isset($parts['fragment'])) {
            throw new \InvalidArgumentException('valid http(s) base url is required');
        }
        if ($key === '' || $env === '') {
            throw new \InvalidArgumentException('key and env are required');
        }
        $contextJson = json_encode((object) $context, JSON_THROW_ON_ERROR | JSON_UNESCAPED_UNICODE);
        if (strlen($contextJson) > 8 * 1024) {
            throw new \InvalidArgumentException('context exceeds the 8 KiB limit');
        }
        $this->instance = bin2hex(random_bytes(8));
        $this->reporter = $experiments ? new ExperimentReporter($this->postEvents(...)) : null;
    }

    public function isEnabled(string $key): bool
    {
        return $this->getValue($key) === true;
    }

    public function getValue(string $key, mixed $fallback = null): mixed
    {
        [$values, $assignments] = $this->snapshot;
        if (isset($assignments[$key])) {
            $this->reporter?->expose($assignments[$key]);
        }
        return array_key_exists($key, $values) ? $values[$key] : $fallback;
    }

    public function track(string $metric, float $value = 1.0): void
    {
        $this->reporter?->track($this->snapshot[1], $metric, $value);
    }

    public function close(): void
    {
        $this->closed = true;
        $this->reporter?->stop();
        if (!$this->running) {
            $this->reporter?->drain();
        }
    }

    public function run(): void
    {
        $this->running = true;
        try {
            $this->stream();
        } finally {
            $this->running = false;
            $this->reporter?->drain();
        }
    }

    private function stream(): void
    {
        $path = '/api/environments/' . rawurlencode($this->env) . '/stream';
        while (!$this->closed) {
            try {
                $this->consume($path);
            } catch (Throwable $error) {
                if ($this->closed) {
                    return;
                }
                if (str_starts_with($error->getMessage(), 'bullship: permanent:')) {
                    throw $error;
                }
                error_log('Bullship stream reconnecting: ' . $error->getMessage());
            }
            if ($this->closed) {
                return;
            }
            $ceiling = min(max(0.01, $this->reconnectMax), 2 ** min($this->attempt++, 16));
            $wait = min($this->retryAfter, $this->reconnectMax) + lcg_value() * $ceiling;
            $this->retryAfter = 0;
            $this->pause($wait);
        }
    }

    private function pause(float $seconds): void
    {
        $until = hrtime(true) + $seconds * 1e9;
        $longest = $this->reporter === null ? INF : 1.0;
        for ($left = $seconds; !$this->closed && $left > 0; $left = ($until - hrtime(true)) / 1e9) {
            usleep((int) ceil(min($left, $longest) * 1_000_000));
            $this->reporter?->tick();
        }
    }

    private function consume(string $path): void
    {
        $context = base64_encode(json_encode((object) $this->context, JSON_THROW_ON_ERROR | JSON_UNESCAPED_UNICODE));
        $headers = ['Accept: text/event-stream', "Bullship-Context: $context"];
        if ($this->reporter !== null) {
            $headers[] = 'Bullship-Experiments: 1';
        }
        $socket = $this->open('GET', $path, $headers, '', 10);
        try {
            $received = $this->receive($socket);
            $body = $this->readHead($received);
            $this->readEvents($body);
        } finally {
            fclose($socket);
        }
    }

    private function open(string $method, string $path, array $headers, string $body, float $seconds)
    {
        $deadline = hrtime(true) + $seconds * 1e9;
        $parts = parse_url($this->url);
        $secure = strtolower($parts['scheme']) === 'https';
        $address = ($secure ? 'tls://' : 'tcp://') . $parts['host'] . ':' . ($parts['port'] ?? ($secure ? 443 : 80));
        $socket = @stream_socket_client($address, $errno, $errstr, $seconds, STREAM_CLIENT_CONNECT);
        if ($socket === false) {
            throw new RuntimeException("bullship: connection failed: $errstr ($errno)");
        }
        $request = implode("\r\n", [
            "$method " . rtrim($parts['path'] ?? '', '/') . "$path HTTP/1.1",
            'Host: ' . $parts['host'] . (isset($parts['port']) ? ':' . $parts['port'] : ''),
            "Authorization: Bearer {$this->key}",
            'User-Agent: bullship-php/' . self::VERSION,
            "X-Bullship-Instance: {$this->instance}",
            'Connection: close',
            ...$headers,
        ]) . "\r\n\r\n" . $body;
        stream_set_blocking($socket, false);
        while ($request !== '') {
            $read = $except = null;
            $writable = [$socket];
            $written = @stream_select($read, $writable, $except, 0, 100_000) ? @fwrite($socket, $request) : 0;
            if ($written === false || hrtime(true) > $deadline) {
                fclose($socket);
                throw new RuntimeException('bullship: could not send the request');
            }
            $request = substr($request, $written);
        }
        stream_set_blocking($socket, true);
        return $socket;
    }

    private function postEvents(string $body, float $seconds): int
    {
        $deadline = hrtime(true) + $seconds * 1e9;
        $headers = ['Content-Type: application/json', 'Content-Length: ' . strlen($body)];
        $socket = $this->open('POST', '/api/experiment-events', $headers, $body, $seconds);
        try {
            stream_set_blocking($socket, false);
            $head = '';
            while (!str_contains($head, "\n")) {
                if (feof($socket) || strlen($head) > self::MAX_HEAD_BYTES || hrtime(true) > $deadline) {
                    throw new RuntimeException('bullship: no response to experiment events');
                }
                $readable = [$socket];
                $write = $except = null;
                if (@stream_select($readable, $write, $except, 0, 100_000)) {
                    $head .= fread($socket, 8 << 10);
                }
            }
            return self::status($head);
        } finally {
            fclose($socket);
        }
    }

    private function receive($socket): \Generator
    {
        stream_set_timeout($socket, 1);
        $last = hrtime(true);
        while (!$this->closed) {
            $this->reporter?->tick();
            $readable = [$socket];
            $none = null;
            $selected = @stream_select($readable, $none, $none, 1);
            $part = $selected ? fread($socket, 64 << 10) : '';
            if ($part !== '' && $part !== false) {
                $last = hrtime(true);
                yield $part;
            } elseif ($selected && feof($socket)) {
                return;
            } elseif (hrtime(true) - $last > $this->idleTimeout * 1e9) {
                throw new RuntimeException("bullship: the server sent nothing for {$this->idleTimeout} s");
            }
        }
    }

    private function readHead(\Generator $received): \Generator
    {
        $head = '';
        for (; $received->valid() && strlen($head) <= self::MAX_HEAD_BYTES; $received->next()) {
            $head .= $received->current();
            if (($end = strpos($head, "\r\n\r\n")) !== false) {
                break;
            }
        }
        if (!isset($end) || $end === false) {
            throw new RuntimeException('bullship: invalid HTTP response');
        }
        $rest = substr($head, $end + 4);
        $head = substr($head, 0, $end);
        $status = self::status($head);
        if ($status === 401 || $status === 403) {
            throw new RuntimeException("bullship: permanent: stream returned $status");
        }
        if ($status !== 200) {
            $this->retryAfter = preg_match('/^retry-after:\s*(\d{1,9})\s*$/im', $head, $match) ? (int) $match[1] : 0;
            throw new RuntimeException("bullship: stream returned $status");
        }
        $body = self::after($rest, $received);
        return preg_match('/^transfer-encoding:.*\bchunked\s*$/im', $head) ? self::dechunk($body) : $body;
    }

    private static function status(string $head): int
    {
        if (!preg_match('/^HTTP\/\d(?:\.\d)?\s+(\d{3})/', $head, $match)) {
            throw new RuntimeException('bullship: invalid HTTP response');
        }
        return (int) $match[1];
    }

    private static function after(string $rest, \Generator $received): \Generator
    {
        if ($rest !== '') {
            yield $rest;
        }
        for ($received->next(); $received->valid(); $received->next()) {
            yield $received->current();
        }
    }

    private static function dechunk(\Generator $body): \Generator
    {
        $left = 0;
        $header = '';
        foreach ($body as $part) {
            for ($at = 0; $at < strlen($part);) {
                if ($left > 0) {
                    $data = substr($part, $at, $left);
                    $at += strlen($data);
                    $left -= strlen($data);
                    yield $data;
                    continue;
                }
                $header .= $part[$at++];
                if (!str_ends_with($header, "\n") || $header === "\r\n") {
                    $header = $header === "\r\n" ? '' : $header;
                    if (strlen($header) > 1024) {
                        throw new RuntimeException('bullship: invalid HTTP chunk');
                    }
                    continue;
                }
                if (!preg_match('/^[0-9a-f]{1,8}\b/i', $header, $match)) {
                    throw new RuntimeException('bullship: invalid HTTP chunk');
                }
                $left = (int) hexdec($match[0]);
                $header = '';
                if ($left === 0) {
                    return;
                }
            }
        }
    }

    private function readEvents(\Generator $body): void
    {
        $event = '';
        $data = [];
        $size = 0;
        $buffer = '';
        $assignments = [];
        foreach ($body as $part) {
            $searched = strlen($buffer);
            $buffer .= $part;
            $start = 0;
            while (($end = strpos($buffer, "\n", max($start, $searched))) !== false) {
                $line = rtrim(substr($buffer, $start, $end - $start), "\r");
                $size += $end + 1 - $start;
                $start = $end + 1;
                self::checkSize($size);
                if ($line === '') {
                    if ($event === 'flags' && $data !== []) {
                        $this->apply(implode("\n", $data), $assignments);
                        $assignments = [];
                    } elseif ($event === 'experiments' && $data !== [] && $this->reporter !== null) {
                        $assignments = self::assignments(implode("\n", $data));
                    }
                    $event = '';
                    $data = [];
                    $size = 0;
                } elseif (str_starts_with($line, 'event:')) {
                    $event = trim(substr($line, 6));
                } elseif (str_starts_with($line, 'data:')) {
                    $value = substr($line, 5);
                    $data[] = str_starts_with($value, ' ') ? substr($value, 1) : $value;
                }
                if ($this->closed) {
                    return;
                }
            }
            $buffer = $start === 0 ? $buffer : substr($buffer, $start);
            self::checkSize($size + strlen($buffer));
        }
    }

    private static function checkSize(int $size): void
    {
        if ($size > self::MAX_EVENT_BYTES) {
            throw new RuntimeException('bullship: SSE event exceeds size limit');
        }
    }

    private function apply(string $json, array $assignments): void
    {
        $next = self::object($json, 'flags');
        [$values, $previous] = $this->snapshot;
        $changed = !$this->received || $next !== $values;
        $this->reporter?->forgetEnded($previous, $assignments);
        $this->snapshot = [$next, $assignments];
        $this->received = true;
        $this->attempt = 0;
        if ($changed && is_callable($this->onChange)) {
            ($this->onChange)($next);
        }
    }

    private static function assignments(string $json): array
    {
        $assignments = self::object($json, 'experiments');
        foreach ($assignments as $assignment) {
            if (!is_string($assignment['experiment'] ?? null) || !is_string($assignment['unit'] ?? null)
                || !is_int($assignment['variant'] ?? null) || !is_array($assignment['metrics'] ?? null)) {
                throw new RuntimeException('bullship: invalid experiments event');
            }
        }
        return $assignments;
    }

    private static function object(string $json, string $event): array
    {
        $decoded = json_decode($json, true, 512, JSON_THROW_ON_ERROR);
        if (!is_array($decoded) || !str_starts_with(ltrim($json), '{')) {
            throw new RuntimeException("bullship: $event event must be a JSON object");
        }
        return $decoded;
    }
}

final class ExperimentReporter
{
    private const INTERVAL_NANOSECONDS = 10_000_000_000;
    private const CLOSE_NANOSECONDS = 5_000_000_000;
    private const MAX_BATCH_AGE_NANOSECONDS = 30 * 60 * 1_000_000_000;
    private const DROP_REPORT_NANOSECONDS = 60_000_000_000;
    private const REQUEST_SECONDS = 5.0;
    private const BATCH = 500;
    private const MAX_QUEUED = 10_000;
    private const MAX_SEEN = 10_000;
    private const MAX_UNIT_BYTES = 128;
    private const MAX_VALUE = 1e12;

    private array $seen = [];
    private array $exposures = [];
    private array $values = [];
    private int $dropped = 0;
    private ?int $dropReported = null;
    private ?string $unsent = null;
    private int $unsentSince = 0;
    private int $nextRound;
    private ?int $deadline = null;
    private bool $sending = false;

    public function __construct(private readonly \Closure $request)
    {
        $this->nextRound = hrtime(true) + self::INTERVAL_NANOSECONDS;
    }

    public function forgetEnded(array $previous, array $next): void
    {
        if (array_diff(array_column($previous, 'experiment'), array_column($next, 'experiment')) !== []) {
            $this->seen = [];
        }
    }

    public function expose(array $assignment): void
    {
        ['experiment' => $experiment, 'unit' => $unit, 'variant' => $variant] = $assignment;
        $pair = "$experiment\n$unit";
        if ($this->deadline !== null || isset($this->seen[$pair]) || !$this->fits($unit)) {
            return;
        }
        if (count($this->seen) >= self::MAX_SEEN) {
            unset($this->seen[array_key_first($this->seen)]);
        }
        $this->seen[$pair] = true;
        $this->exposures[] = ['experiment' => $experiment, 'unit' => $unit, 'variant' => $variant, 'at' => self::now()];
    }

    public function track(array $assignments, string $metric, float $value): void
    {
        if ($this->deadline !== null || !(abs($value) <= self::MAX_VALUE)) {
            return;
        }
        foreach ($assignments as ['experiment' => $experiment, 'unit' => $unit, 'metrics' => $metrics]) {
            if (in_array($metric, $metrics, true) && $this->fits($unit)) {
                $this->values[] = ['experiment' => $experiment, 'metric' => $metric, 'unit' => $unit, 'value' => $value, 'at' => self::now()];
            }
        }
    }

    public function tick(): void
    {
        $full = $this->unsent === null && count($this->exposures) + count($this->values) >= self::BATCH;
        if ($full || hrtime(true) >= $this->nextRound) {
            $this->send(null);
        }
    }

    public function stop(): void
    {
        $this->deadline ??= hrtime(true) + self::CLOSE_NANOSECONDS;
    }

    public function drain(): void
    {
        $this->send(hrtime(true) + self::CLOSE_NANOSECONDS);
    }

    private function send(?int $until): void
    {
        if ($this->sending) {
            return;
        }
        $this->sending = true;
        try {
            $this->nextRound = hrtime(true) + self::INTERVAL_NANOSECONDS;
            $this->reportDropped();
            while ($this->take()) {
                $limit = $this->deadline ?? $until;
                $seconds = $limit === null ? self::REQUEST_SECONDS : min(self::REQUEST_SECONDS, ($limit - hrtime(true)) / 1e9);
                if ($seconds <= 0 || !$this->post($seconds)) {
                    return;
                }
            }
        } finally {
            $this->sending = false;
        }
    }

    private function take(): bool
    {
        if ($this->unsent !== null) {
            return true;
        }
        $exposures = array_slice($this->exposures, 0, self::BATCH);
        array_splice($this->exposures, 0, count($exposures));
        $values = array_slice($this->values, 0, self::BATCH - count($exposures));
        array_splice($this->values, 0, count($values));
        if ($exposures === [] && $values === []) {
            return false;
        }
        $batch = ['id' => bin2hex(random_bytes(16)), 'exposures' => $exposures, 'values' => $values];
        $this->unsent = json_encode($batch, JSON_THROW_ON_ERROR | JSON_UNESCAPED_UNICODE);
        $this->unsentSince = hrtime(true);
        return true;
    }

    private function post(float $seconds): bool
    {
        try {
            $status = ($this->request)($this->unsent, $seconds);
            $accepted = $status >= 200 && $status < 300;
            $refused = $status >= 400 && $status < 500 && $status !== 408 && $status !== 429;
            $error = $accepted ? null : "bullship: experiment events returned $status";
        } catch (RuntimeException $failure) {
            $accepted = $refused = false;
            $error = $failure->getMessage();
        }
        if ($accepted || $refused || hrtime(true) - $this->unsentSince > self::MAX_BATCH_AGE_NANOSECONDS) {
            $this->unsent = null;
        }
        if ($error !== null) {
            error_log($error);
        }
        return $accepted;
    }

    private function reportDropped(): void
    {
        $dropped = $this->dropped;
        if ($dropped === 0 || ($this->dropReported !== null && hrtime(true) - $this->dropReported < self::DROP_REPORT_NANOSECONDS)) {
            return;
        }
        $this->dropped -= $dropped;
        $this->dropReported = hrtime(true);
        error_log("bullship: dropped $dropped experiment events, because the queue is full");
    }

    private function fits(string $unit): bool
    {
        if (strlen($unit) > self::MAX_UNIT_BYTES) {
            return false;
        }
        if (count($this->exposures) + count($this->values) < self::MAX_QUEUED) {
            return true;
        }
        $this->dropped++;
        return false;
    }

    private static function now(): int
    {
        return (int) (microtime(true) * 1000);
    }
}
