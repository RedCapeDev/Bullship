<?php

declare(strict_types=1);

require __DIR__ . '/../src/BullshipClient.php';

use Bullship\Sdk\BullshipClient;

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
