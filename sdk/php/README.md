# Bullship PHP SDK

PHP 8.1+ streaming client for long-running PHP workers. The client owns a
blocking SSE loop; call `run()` from a worker process. It keeps the last snapshot
during reconnects and invokes the optional callback when the flags change.

```php
use Bullship\Sdk\BullshipClient;

$flags = new BullshipClient(
    'http://bullship.flags.svc',
    getenv('BULLSHIP_API_KEY'),
    'production',
    ['userId' => '42', 'country' => 'PL'],
    fn (array $values) => $worker->wakeUp(),
);

// Start this in a long-running worker; close() exits the loop.
$flags->run();
```

`isEnabled($key)` and `getValue($key, $fallback)` read the latest evaluated
snapshot. A 401/403 is permanent and surfaced as `RuntimeException`. No
extension or Composer dependency is required.
