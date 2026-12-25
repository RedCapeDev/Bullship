<?php

declare(strict_types=1);

require __DIR__ . '/../../php/src/BullshipClient.php';

use Bullship\Sdk\BullshipClient;

[$parent, $child] = stream_socket_pair(STREAM_PF_UNIX, STREAM_SOCK_STREAM, 0);
$driver = getmypid();
pcntl_signal(SIGUSR1, SIG_IGN);
if (pcntl_fork() === 0) {
    fclose($parent);
    stream_set_blocking(STDIN, false);
    while (!feof(STDIN) && posix_getppid() === $driver) {
        $line = fgets(STDIN);
        if ($line !== false) {
            fwrite($child, $line);
        }
        posix_kill($driver, SIGUSR1);
        usleep(5_000);
    }
    exit(0);
}
fclose($child);
stream_set_blocking($parent, false);

$client = null;
$snapshot = false;
$failure = null;
$readyUntil = null;
$running = false;
$closing = false;

$answer = static function (array $answer): void {
    fwrite(STDOUT, json_encode($answer, JSON_THROW_ON_ERROR | JSON_PRESERVE_ZERO_FRACTION) . "\n");
};

$execute = static function (array $c) use (&$client, &$snapshot, &$readyUntil, &$running, &$closing, $answer): void {
    switch ($c['op']) {
        case 'new':
            $client = new BullshipClient(
                $c['url'],
                $c['key'],
                $c['env'],
                $c['context'],
                static function () use (&$snapshot): void {
                    $snapshot = true;
                },
                $c['reconnectMs'] / 1000,
                $c['idleMs'] / 1000,
                $c['experiments'],
            );
            $answer(['value' => null]);
            break;
        case 'ready':
            $readyUntil = microtime(true) + $c['timeoutMs'] / 1000;
            break;
        case 'enabled':
            $answer(['value' => $client->isEnabled($c['flag'])]);
            break;
        case 'value':
            $answer(['value' => $client->getValue($c['flag'], $c['fallback'])]);
            break;
        case 'readMany':
            for ($i = 0; $i < $c['count']; $i++) {
                $client->getValue($c['flag']);
            }
            $answer(['value' => null]);
            break;
        case 'track':
            $value = match ($c['value']) {
                'NaN' => NAN,
                'Infinity' => INF,
                '-Infinity' => -INF,
                default => $c['value'],
            };
            for ($i = 0; $i < $c['count']; $i++) {
                $value === null ? $client->track($c['metric']) : $client->track($c['metric'], $value);
            }
            $answer(['value' => null]);
            break;
        case 'close':
            $client->close();
            if ($running) {
                $closing = true;
            } else {
                $answer(['value' => null]);
            }
            break;
    }
};

pcntl_async_signals(true);
pcntl_signal(SIGUSR1, static function () use ($parent, $execute, $answer, &$snapshot, &$failure, &$readyUntil): void {
    if ($readyUntil !== null) {
        if ($snapshot || $failure !== null || microtime(true) > $readyUntil) {
            $readyUntil = null;
            $answer($snapshot ? ['value' => null] : ['error' => $failure ?? 'not ready']);
        }
        return;
    }
    $line = fgets($parent);
    if ($line !== false) {
        $execute(json_decode($line, true, 512, JSON_THROW_ON_ERROR));
    }
});

while ($client === null && !feof($parent)) {
    usleep(1_000);
}
$running = true;
try {
    $client?->run();
} catch (RuntimeException $error) {
    $failure = $error->getMessage();
}
$running = false;
if ($closing) {
    $answer(['value' => null]);
}
while (!feof($parent)) {
    usleep(1_000);
}
