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

    private array $values = [];
    private bool $closed = false;
    private bool $received = false;
    private int $attempt = 0;
    private int $retryAfter = 0;
    private readonly string $instance;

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
    }

    public function isEnabled(string $key): bool
    {
        return ($this->values[$key] ?? null) === true;
    }

    public function getValue(string $key, mixed $fallback = null): mixed
    {
        return array_key_exists($key, $this->values) ? $this->values[$key] : $fallback;
    }

    public function close(): void
    {
        $this->closed = true;
    }

    public function run(): void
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
        for ($left = $seconds; !$this->closed && $left > 0; $left = ($until - hrtime(true)) / 1e9) {
            usleep((int) ceil($left * 1_000_000));
        }
    }

    private function consume(string $path): void
    {
        $parts = parse_url($this->url);
        $secure = strtolower($parts['scheme']) === 'https';
        $address = ($secure ? 'tls://' : 'tcp://') . $parts['host'] . ':' . ($parts['port'] ?? ($secure ? 443 : 80));
        $socket = stream_socket_client($address, $errno, $errstr, 10, STREAM_CLIENT_CONNECT);
        if ($socket === false) {
            throw new RuntimeException("bullship: connection failed: $errstr ($errno)");
        }
        try {
            $context = base64_encode(json_encode((object) $this->context, JSON_THROW_ON_ERROR | JSON_UNESCAPED_UNICODE));
            $target = rtrim($parts['path'] ?? '', '/') . $path;
            $hostHeader = $parts['host'] . (isset($parts['port']) ? ':' . $parts['port'] : '');
            fwrite($socket, "GET $target HTTP/1.1\r\n"
                . "Host: $hostHeader\r\n"
                . "Accept: text/event-stream\r\n"
                . "Authorization: Bearer {$this->key}\r\n"
                . "Bullship-Context: $context\r\n"
                . 'User-Agent: bullship-php/' . self::VERSION . "\r\n"
                . "X-Bullship-Instance: {$this->instance}\r\n"
                . "Connection: close\r\n\r\n");
            $received = $this->receive($socket);
            $body = $this->readHead($received);
            $this->readEvents($body);
        } finally {
            fclose($socket);
        }
    }

    private function receive($socket): \Generator
    {
        stream_set_timeout($socket, 1);
        $last = hrtime(true);
        while (!$this->closed) {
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
        if (!preg_match('/^HTTP\/\d(?:\.\d)?\s+(\d{3})/', $head, $match)) {
            throw new RuntimeException('bullship: invalid HTTP response');
        }
        $status = (int) $match[1];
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
                        $this->apply(implode("\n", $data));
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

    private function apply(string $json): void
    {
        $next = json_decode($json, true, 512, JSON_THROW_ON_ERROR);
        if (!is_array($next) || !str_starts_with(ltrim($json), '{')) {
            throw new RuntimeException('bullship: flags event must be a JSON object');
        }
        $changed = !$this->received || $next !== $this->values;
        $this->values = $next;
        $this->received = true;
        $this->attempt = 0;
        if ($changed && is_callable($this->onChange)) {
            ($this->onChange)($next);
        }
    }
}
