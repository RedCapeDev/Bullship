---
title: SDKs
description: Which Bullship SDK to use, how all SDKs behave during outages, how to gate readiness and choose safe defaults.
---

# SDKs

## Choose a Bullship SDK

| Language | Evaluation | Key | Updates | Requires | Page |
|---|---|---|---|---|---|
| Go | in your process, from the environment config | server | stream, with polling fallback | Go 1.27.5 | [Go](go.md) |
| TypeScript and JavaScript | on the server, for one context | client (or server) | stream | browser or Node 20 and later | [TypeScript](typescript.md) |
| Python | on the server | client (or server) | stream, background thread | Python 3.10 | [Remote clients](remote-clients.md#python-sdk) |
| Java | on the server | client (or server) | stream, background thread | Java 11 | [Remote clients](remote-clients.md#java-sdk) |
| .NET | on the server | client (or server) | stream, background task | .NET 8 | [Remote clients](remote-clients.md#net-sdk) |
| Rust | on the server | client (or server) | stream, Tokio task | Tokio runtime | [Remote clients](remote-clients.md#rust-sdk) |
| PHP | on the server | client (or server) | stream, blocking loop | PHP 8.1 | [Remote clients](remote-clients.md#php-sdk) |
| Ruby | on the server | client (or server) | stream, background thread | Ruby 3.1 | [Remote clients](remote-clients.md#ruby-sdk) |

For another language, follow the [wire protocol](protocol.md) or use an [OpenFeature OFREP provider](openfeature.md).

A remote-evaluation client holds values for one context, such as one user. It fits a browser or a mobile application. A server that handles many users needs the Go SDK or one `evaluate` request per user ([protocol](protocol.md#evaluate-flags-with-one-request)).

## Install state of the SDKs

The repository's release workflow publishes the server image and the Helm chart. It publishes no SDK to a package registry. Each SDK page shows how to use the SDK from a source checkout.

## What every SDK does during an outage

A Bullship server runs as one pod. An upgrade or a node drain stops it for a few seconds. Every SDK keeps the last flags it received and uses them while the server is down, and reconnects by itself. An outage means that nobody can change flags.

A process that starts while the server is down has no flags. The Go SDK can keep the last config in a file ([`CacheFile`](go.md#keep-the-config-across-restarts)) and the TypeScript SDK can keep the last values in your storage ([`storage`](typescript.md#keep-values-across-restarts)). The Python SDK can [store values in a file](remote-clients.md#python-sdk) with `cache_file`. The other SDKs keep flags in memory only.

## Differences between the SDKs

| SDK | 401 or 403 | Longest reconnect wait | Honours `Retry-After` | Replaces a silent stream after | Reports errors through |
|---|---|---|---|---|---|
| Go | retries forever | 30 s, configurable | yes | 50 s | `OnError` |
| TypeScript | stops, `ready()` rejects | 30 s, configurable | yes | 50 s, configurable | `ready()`; `onError` covers only experiment events and [storage](typescript.md#keep-values-across-restarts) |
| Python | stops, `ready()` raises | 30 s, configurable | yes | 50 s, configurable | `on_error` |
| Java | stops, `ready()` throws | 30 s, configurable | yes | 50 s, configurable | `java.util.logging` |
| .NET | stops, `ReadyAsync` throws | 30 s, configurable | yes | 50 s, configurable | `onError`, else stderr |
| Rust | stops, `ready` returns `Err` | 30 s, configurable | yes | 50 s, configurable | stderr |
| PHP | `run()` throws | 30 s, configurable | yes | 50 s, configurable | `error_log` |
| Ruby | stops, `ready` raises | 30 s, configurable | yes | 50 s, configurable | `on_error`, else stderr |

Every SDK waits a random time before it reconnects, so that clients do not all return at the same moment after a restart. The first wait is below 1 s, and the limit doubles after each failed attempt, up to the longest wait. The wait starts again below 1 s only after flags arrive, so a server that answers with errors is asked less and less often. A `Retry-After` header with a number of seconds adds that time to the wait, up to the longest wait.

Every SDK runs the same contract tests in `sdk/contract`. They cover the request, the values, the stream format, reconnects, experiment events and `close`.

## Gate readiness on the first config

A pod that takes traffic before it has the flags uses the defaults in your code. Make the readiness probe wait for the SDK.

Go:

```go
http.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
	select {
	case <-client.Ready():
		w.WriteHeader(http.StatusOK)
	default:
		http.Error(w, "flags not loaded", http.StatusServiceUnavailable)
	}
})
```

TypeScript:

```ts
let flagsLoaded = false
flags.ready().then(() => (flagsLoaded = true), (e) => console.error(e))
app.get('/readyz', (_req, res) => res.sendStatus(flagsLoaded ? 200 : 503))
```

A pod that is already running keeps its flags while Bullship is down. Only new pods wait. If Bullship is down during a rollout of your application, the rollout waits too, and the old pods keep serving with their flags. With a stored copy, new pods of a Go or TypeScript application become ready from it instead.

Where nothing can wait, such as a script or a browser page, wait with a timeout, for example `await flags.ready({ timeoutMs: 3000 })`, and continue with the defaults after it. The client keeps trying after the timeout.

## Make both flag defaults the safe state

A flag has two defaults.

| Default | Where you set it | When it applies |
|---|---|---|
| In code | the fallback argument, for example `client.Bool(key, ctx, def)` or `getValue(key, fallback)`; `isEnabled` gives false | before the first config, and for a flag that does not exist or that the key cannot see |
| On the server | the default value of the flag state | when the flag is disabled, and when no rule matches |

Set both to the value that is safe when nobody has decided anything: the old code path, the feature off. Then a new pod, a deleted flag and a disabled flag all behave the same.

## Errors from a wrong key or environment

- A 401 or 403 does not go away on its own. The Go SDK keeps trying and passes each failure to `Options.OnError`, so log it. The other SDKs stop for good. Create a new client after you fix the key.
- A server key or client key that names another environment gets 403.
- A 401 also follows when the key is revoked or its environment is deleted. A client that was ready keeps its last values. TypeScript reports nothing then, because its `ready()` promise has already resolved, unless it still serves [stored values](typescript.md#keep-values-across-restarts).
- A 404, a 5xx and a connection error are retried.
- A server with no free stream answers 503 with `Retry-After`. Each SDK waits that long before it asks for a stream again. The Go SDK also reads the config with a plain request before each wait.

Status codes are listed in the [protocol](protocol.md#status-codes-and-retries-of-an-sdk-request).
