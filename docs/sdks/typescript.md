---
title: TypeScript SDK
description: "Install and use the Bullship TypeScript SDK in browsers and Node: options, methods, readiness and reconnect behaviour."
---

# TypeScript SDK

The TypeScript SDK `@bullship/sdk` receives the flag values that the server evaluates for one context. It works in browsers and in Node 20 and later. It has no runtime dependencies and uses `fetch` streams, not `EventSource`. It ships as an ES module with type declarations.

## Install the TypeScript SDK

The package `@bullship/sdk` (version 0.1.0) is not published by the repository's workflows. Build it from a source checkout and install the directory:

```bash
cd bullship/sdk/js
npm ci
npm run build
cd /path/to/your/app
npm install /path/to/bullship/sdk/js
```

## Use the TypeScript SDK

```ts
import { BullshipClient } from '@bullship/sdk'

const flags = new BullshipClient({
  url: 'https://flags.example.com',
  key: clientKey,
  env: 'production',
  context: { userId: '42', country: 'PL' },
})

const off = flags.on('change', (values) => render(values))
await flags.ready({ timeoutMs: 3000 }).catch((e) => console.warn(e))

if (flags.isEnabled('new-checkout')) {
  showNewCheckout()
}

off()
flags.close()
```

A browser application needs its origin in `BULLSHIP_CORS_ORIGINS` on the server, unless it has the same origin as the server. Use a client key in a browser.

## TypeScript SDK options

| Option | Type | Default | Meaning |
|---|---|---|---|
| `url` | `string` | required | server base URL; trailing slashes are removed |
| `key` | `string` | required | client key (a server key also works) |
| `env` | `string` | required | environment key |
| `context` | `Record<string, unknown>` | `{}` | attributes to evaluate for; at most 8192 bytes as JSON |
| `reconnectMs` | `number` | 30000 | longest wait between two attempts; 0, a negative number or NaN give the default |
| `idleMs` | `number` | 50000 | reconnect when the stream sends nothing for this long; 0, a negative number or NaN give the default |

The constructor starts the connection at once and does not validate the options. A wrong URL, or a context over 8192 bytes (the server answers 400), leads to endless retries. Use a `ready` timeout to detect this.

## TypeScript SDK methods

| Method | Behaviour |
|---|---|
| `ready(o?: { timeoutMs?: number }): Promise<void>` | resolves after the first values. Rejects on 401 or 403. With `timeoutMs`, also rejects when that time passes, and the client keeps trying |
| `isEnabled(key: string): boolean` | true only when the value is the JSON boolean `true` |
| `getValue<T>(key: string, fallback: T): T` | the value, or `fallback` when the flag is absent. The type `T` is not checked at run time |
| `setContext(ctx): void` | reconnects with the new context. The old values stay until the new ones arrive. Does nothing to the connection after `close` |
| `on('change', fn): () => void` | calls `fn(values)` for the first values and then when they differ. Returns a function that removes the listener. Any other event name throws |
| `close(): void` | stops the connection and the retries |

The package also exports the types `Options` and `Context`.

## TypeScript SDK readiness and failures

- `ready()` without a timeout never settles while the server is unreachable. A `close` call before the first values leaves it pending.
- A 401 or 403 stops the client. `ready()` rejects with an error such as `bullship: /api/environments/production/stream returned 401`. An unhandled rejection does not crash the process.
- After a successful `ready()`, a later 401 or 403 stops updates without any signal. The values stay.
- A call to `setContext` after a 401 or 403 tries to connect again. A `ready()` promise that rejected stays rejected.
- The client has no error callback.
- Keep `change` listeners from throwing. A listener that throws drops the current connection.

## TypeScript SDK reconnect behaviour

- The wait is random between 0 and min(`reconnectMs`, min(1000, `reconnectMs`) times 2 to the power of the attempt). Received values reset the attempt.
- On a failed response with `Retry-After`, the client adds that many seconds to the wait, capped at `reconnectMs`.
- The client replaces a stream that sends nothing for `idleMs`.
- An event longer than 16777216 characters drops the connection.

The client runs on the JavaScript event loop, so it needs no locking. Its request headers and events are in the [protocol](protocol.md).
