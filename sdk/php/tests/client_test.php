<?php

declare(strict_types=1);

require __DIR__ . '/../src/BullshipClient.php';
require __DIR__ . '/instant_wait.php';

use Bullship\Sdk\BullshipClient;
use Bullship\Sdk\RecordedWaits;

$server = stream_socket_server('tcp://127.0.0.1:0', $errno, $errstr);
if ($server === false) {
    throw new RuntimeException($errstr, $errno);
}
$address = stream_socket_get_name($server, false);
$port = (int) substr(strrchr($address, ':'), 1);
pcntl_async_signals(true);
pcntl_signal(SIGALRM, static function (): never {
    throw new RuntimeException('timed out waiting for the SDK snapshot');
});
pcntl_alarm(8);
$child = pcntl_fork();
if ($child === -1) {
    throw new RuntimeException('could not fork test server');
}
if ($child === 0) {
    $valid = false;
    $connection = stream_socket_accept($server, 3);
    if ($connection !== false) {
        $request = '';
        while (($line = fgets($connection)) !== false && $line !== "\r\n") {
            $request .= $line;
        }
        $valid = str_contains($request, 'Authorization: Bearer test-key')
            && str_contains($request, 'eyJ1c2VySWQiOiI0MiJ9');
        fwrite($connection, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n"
            . "event: flags\ndata: {\"checkout\":true,\"count\":3}\n\n");
        fflush($connection);
        usleep(100_000);
        fclose($connection);
    }
    fclose($server);
    exit($valid ? 0 : 2);
}

$changed = false;
$client = new BullshipClient(
    "http://127.0.0.1:$port",
    'test-key',
    'prod',
    ['userId' => '42'],
    function (array $values) use (&$changed, &$client): void {
        $changed = true;
        $client->close();
    },
);
$client->run();
pcntl_alarm(0);
pcntl_waitpid($child, $status);
fclose($server);
if (pcntl_wifexited($status) === false || pcntl_wexitstatus($status) !== 0) {
    throw new RuntimeException('test server assertion failed');
}
if (!$changed || !$client->isEnabled('checkout')
    || $client->getValue('count', 0) !== 3
    || $client->getValue('missing', 'fallback') !== 'fallback') {
    throw new RuntimeException('snapshot evaluation failed');
}

$head = "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n";
$snapshot = "event: flags\ndata: {\"round\":%d}\n\n";
$malformed = "event: flags\ndata: {\n\n";
$event = sprintf($snapshot, 2);
$chunk = static fn (string $part): string => dechex(strlen($part)) . "\r\n$part\r\n";
$responses = [
    "HTTP/1.1 503 Service Unavailable\r\n\r\n",
    $head,
    $head,
    $head . sprintf($snapshot, 1) . $malformed,
    $head,
    "HTTP/1.1 200 OK\r\ntransfer-encoding: Chunked\r\n\r\n" . $chunk(substr($event, 0, 20)) . $chunk(substr($event, 20)),
];
$server = stream_socket_server('tcp://127.0.0.1:0', $errno, $errstr);
if ($server === false) {
    throw new RuntimeException($errstr, $errno);
}
$address = stream_socket_get_name($server, false);
pcntl_alarm(8);
$child = pcntl_fork();
if ($child === -1) {
    throw new RuntimeException('could not fork test server');
}
if ($child === 0) {
    foreach ($responses as $response) {
        $connection = stream_socket_accept($server, 3);
        while (($line = fgets($connection)) !== false && $line !== "\r\n") {
        }
        fwrite($connection, $response);
        if ($response === end($responses)) {
            fgets($connection);
        }
        fclose($connection);
    }
    exit(0);
}
RecordedWaits::$seconds = [];
$client = new BullshipClient(
    "http://$address",
    'test-key',
    'prod',
    onChange: function (array $values) use (&$client): void {
        if ($values['round'] === 2) {
            $client->close();
        }
    },
);
$client->run();
pcntl_alarm(0);
pcntl_waitpid($child, $status);
fclose($server);
if (RecordedWaits::$seconds !== [1, 2, 4, 1, 2]) {
    throw new RuntimeException('backoff was ' . json_encode(RecordedWaits::$seconds));
}
