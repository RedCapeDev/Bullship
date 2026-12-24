<?php

declare(strict_types=1);

namespace Bullship\Sdk;

use RuntimeException;
use Throwable;

final class BullshipClient
{
    private const MAX_EVENT_BYTES = 16 << 20;

    private array $values = [];
    private bool $closed = false;
    private bool $received = false;
    private int $attempt = 0;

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
            } catch (RuntimeException $error) {
                if (str_starts_with($error->getMessage(), 'bullship: permanent:')) {
                    throw $error;
                }
                error_log('Bullship stream reconnecting: ' . $error->getMessage());
            } catch (Throwable $error) {
                // Network and malformed-event failures reconnect using bounded jitter.
                error_log('Bullship stream reconnecting: ' . $error->getMessage());
            }
            if ($this->closed) {
                return;
            }
            $ceiling = min(max(0.01, $this->reconnectMax), 2 ** min($this->attempt++, 16));
            usleep((int) (lcg_value() * $ceiling * 1_000_000));
        }
    }

    private function consume(string $path): void
    {
        $parts = parse_url($this->url);
        if (!is_array($parts) || !isset($parts['scheme'], $parts['host'])) {
            throw new RuntimeException('bullship: invalid URL');
        }
        $scheme = strtolower($parts['scheme']);
        if (!in_array($scheme, ['http', 'https'], true)) {
            throw new RuntimeException('bullship: URL scheme must be http or https');
        }
        $port = $parts['port'] ?? ($scheme === 'https' ? 443 : 80);
        $host = ($scheme === 'https' ? 'tls://' : 'tcp://') . $parts['host'] . ':' . $port;
        $socket = stream_socket_client($host, $errno, $errstr, 10, STREAM_CLIENT_CONNECT);
        if ($socket === false) {
            throw new RuntimeException("bullship: connection failed: $errstr ($errno)");
        }
        stream_set_timeout($socket, 55);
        $context = base64_encode(json_encode((object) $this->context, JSON_THROW_ON_ERROR | JSON_UNESCAPED_UNICODE));
        $target = rtrim($parts['path'] ?? '', '/') . $path;
        $hostHeader = $parts['host'] . (isset($parts['port']) ? ':' . $parts['port'] : '');
        $request = "GET $target HTTP/1.1\r\n"
            . "Host: $hostHeader\r\n"
            . "Accept: text/event-stream\r\n"
            . "Authorization: Bearer {$this->key}\r\n"
            . "Bullship-Context: $context\r\n"
            . "Connection: close\r\n\r\n";
        fwrite($socket, $request);
        $statusLine = fgets($socket);
        if ($statusLine === false || !preg_match('/^HTTP\/\d(?:\.\d)?\s+(\d{3})/', $statusLine, $match)) {
            fclose($socket);
            throw new RuntimeException('bullship: invalid HTTP response');
        }
        $status = (int) $match[1];
        $chunked = false;
        while (($header = fgets($socket)) !== false && trim($header) !== '') {
            $chunked = $chunked || preg_match('/^transfer-encoding:.*\bchunked\s*$/i', $header) === 1;
        }
        if ($status === 401 || $status === 403) {
            fclose($socket);
            throw new RuntimeException("bullship: permanent: stream returned $status");
        }
        if ($status !== 200) {
            fclose($socket);
            throw new RuntimeException("bullship: stream returned $status");
        }

        $event = '';
        $data = [];
        $size = 0;
        $chunkLeft = $chunked ? 0 : null;
        while (!$this->closed && ($line = self::readLine($socket, $chunkLeft)) !== false) {
            $size += strlen($line);
            if ($size > self::MAX_EVENT_BYTES) {
                fclose($socket);
                throw new RuntimeException('bullship: SSE event exceeds size limit');
            }
            $line = rtrim($line, "\r\n");
            if ($line === '') {
                if ($event === 'flags' && $data !== []) {
                    $next = json_decode(implode("\n", $data), true, 512, JSON_THROW_ON_ERROR);
                    if (!is_array($next)) {
                        fclose($socket);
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
                $event = '';
                $data = [];
                $size = 0;
            } elseif (str_starts_with($line, ':')) {
                continue;
            } elseif (str_starts_with($line, 'event:')) {
                $event = trim(substr($line, 6));
            } elseif (str_starts_with($line, 'data:')) {
                $value = substr($line, 5);
                $data[] = str_starts_with($value, ' ') ? substr($value, 1) : $value;
            }
        }
        fclose($socket);
    }

    private static function readLine($socket, ?int &$chunkLeft): string|false
    {
        if ($chunkLeft === null) {
            return fgets($socket, self::MAX_EVENT_BYTES + 2);
        }
        $line = '';
        while (!str_ends_with($line, "\n") && strlen($line) <= self::MAX_EVENT_BYTES) {
            if ($chunkLeft === 0) {
                $chunkLeft = self::readChunkSize($socket);
                if ($chunkLeft === 0) {
                    return false;
                }
            }
            $part = fgets($socket, min($chunkLeft, self::MAX_EVENT_BYTES + 1) + 1);
            if ($part === false) {
                return false;
            }
            $chunkLeft -= strlen($part);
            $line .= $part;
        }
        return $line;
    }

    private static function readChunkSize($socket): int
    {
        do {
            $header = fgets($socket, 1024);
        } while ($header === "\r\n");
        if ($header === false) {
            return 0;
        }
        if (!preg_match('/^[0-9a-f]{1,8}\b/i', $header, $match)) {
            throw new RuntimeException('bullship: invalid HTTP chunk');
        }
        return (int) hexdec($match[0]);
    }
}
