---
title: Go SDK
description: Install and use the Bullship Go SDK, which evaluates flags in your process from the environment config.
---

# Go SDK

## Install the Go SDK

The Go SDK is the package `github.com/bullship-industries/bullship/sdk/go`, part of the server's Go module. The module requires Go 1.27.5. No release step publishes it separately.

With read access to the repository, add it with `go get` and set `GOPRIVATE` if the repository is private:

```bash
go get github.com/bullship-industries/bullship/sdk/go@main
```

From a source checkout, point your module at the checkout and run `go mod tidy`:

```text
require github.com/bullship-industries/bullship v0.0.0

replace github.com/bullship-industries/bullship => ../bullship
```

## Use the Go SDK

```go
package main

import (
	"context"
	"log"
	"os"
	"time"

	bullship "github.com/bullship-industries/bullship/sdk/go"
)

func main() {
	ctx := context.Background()
	client, err := bullship.New(ctx, bullship.Options{
		URL:     "http://bullship.flags.svc",
		Key:     os.Getenv("BULLSHIP_API_KEY"),
		Env:     "production",
		App:     "checkout",
		OnError: func(err error) { log.Print(err) },
	})
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	select {
	case <-client.Ready():
	case <-time.After(3 * time.Second):
	}

	if client.Bool("new-checkout", map[string]any{"userId": "42", "country": "PL"}, false) {
		log.Print("new checkout")
	}
}
```

`BULLSHIP_API_KEY` is a variable of this example, not one the SDK reads. Use a server key.

## Go SDK options

| Field of `Options` | Type | Default | Meaning |
|---|---|---|---|
| `URL` | `string` | required | server base URL; a trailing slash is removed |
| `Key` | `string` | required | server key. An admin key can read the config, but metric reports then fail with 403 |
| `Env` | `string` | required | environment key |
| `HTTPClient` | `*http.Client` | a client that follows at most 10 redirects, same scheme and host only | the SDK copies it and adds the identity headers. Your redirect policy replaces the default one. A `Timeout` on it also cuts the stream |
| `PollInterval` | `time.Duration` | 30 s (also for values of 0 or less) | longest wait between two attempts to reach the server |
| `OnError` | `func(error)` | nil | called for connection, status, decoding, metric and experiment event errors. Several goroutines call it, so it must be safe for concurrent use |
| `App` | `string` | empty | sent as `X-Bullship-App`; names your application in [insights](../guides/insights.md) |
| `MetricsInterval` | `time.Duration` | 1 minute (when 0) | how often the SDK reports evaluation counts; a negative value turns counting off |
| `DisableExperiments` | `bool` | `false` | turns off [experiment events](#go-sdk-and-experiments) |
| `CacheFile` | `string` | empty (off) | path of a file that [keeps the last config across restarts](#keep-the-config-across-restarts) |

## Go SDK functions and methods

| Signature | Behaviour |
|---|---|
| `New(ctx context.Context, o Options) (*Client, error)` | returns an error only for an empty `URL`, `Key` or `Env`, or when it cannot create a random instance ID. It does not contact the server before it returns. Cancelling `ctx` stops the background goroutines |
| `(*Client) Ready() <-chan struct{}` | closed after the first config |
| `(*Client) Value(key string, ctx map[string]any) (json.RawMessage, string, bool)` | value, reason, found |
| `(*Client) Bool(key string, ctx map[string]any, def bool) bool` | the value when it is a JSON boolean, else `def` |
| `(*Client) Track(metric string, ctx map[string]any, value float64)` | records a value for the unit in `ctx`, see [experiments](#go-sdk-and-experiments). It does not block and returns nothing |
| `(*Client) Close() error` | stops the goroutines, sends the pending counts and experiment events with a 5 s limit, writes the last config to `CacheFile`, always returns nil. Safe to call more than once |

`Value` returns these results:

| Situation | Value | Reason | Found |
|---|---|---|---|
| no config yet | nil | `not_ready` | false |
| unknown flag | nil | `not_found` | false |
| flag disabled | flag default | `disabled` | true |
| no rule matches | flag default | `default` | true |
| rule matches | rule value | `rule:N` | true |
| rule with variants matches | variant value | `rule:N:variant:M` | true |

The SDK converts the context through JSON before it evaluates, so integers compare as JSON numbers, the same as on the server. `Client` is safe for use by many goroutines. After `Close`, `Value` and `Bool` still answer from the last config.

## Go SDK connection behaviour

- The SDK reads `GET /api/environments/{env}/config/stream` and applies each `config` event.
- When a stream attempt delivers no config, the SDK reads `GET /api/environments/{env}/config` once, with a 10 s limit, before it waits. A proxy that blocks streams therefore still delivers changes.
- The wait between attempts is random between 0 and min(`PollInterval`, 1 s times 2 to the power of the attempt). A stream that delivered a config resets the attempt.
- The SDK replaces a stream that sends nothing for 50 s. This limit is fixed.
- A config larger than 16 MiB is refused.
- The Go SDK has no permanent failure. It retries 401 and 403 too, reports each to `OnError`, and `Ready()` stays open until a config arrives.
- The SDK ignores `Retry-After`.

## Keep the config across restarts

Set `CacheFile` so that an application can start while the server is down.

```go
client, err := bullship.New(ctx, bullship.Options{
	URL:       "http://bullship.flags.svc",
	Key:       os.Getenv("BULLSHIP_API_KEY"),
	Env:       "production",
	CacheFile: "/var/cache/checkout/flags.json",
})
```

- The SDK uses the file when the server gives no config within 3 s or the first attempt fails. `Ready()` then closes. A config from the server replaces the stored one.
- It never uses the file after the server answered 401 or 403.
- The SDK writes the config that it receives to the file, at most once a second and on `Close`. It writes a temporary file with mode `0600` and renames it, so the directory must exist and be writable.
- The file is used only for the same `URL` and `Env`. It is not bound to the key.
- It holds the whole config, with rules and segments, in plain text.
- A missing file is not an error. Other problems with the file go to `OnError`.

Put the file on storage that survives a restart. In a container, this needs a volume.

## Go SDK metrics

The Go SDK counts each found evaluation by flag and reason and posts the counts to `POST /api/metrics` every `MetricsInterval`. It keeps the counts of a failed report for the next one. It splits reports larger than 1000 buckets.

## Go SDK and experiments

While an [experiment](../guides/experiments.md) runs on a flag, `Bool` and `Value` record an exposure when the experiment rule serves the context. Call `Track` when the user does something that a metric measures:

```go
client.Track("purchase", map[string]any{"userId": "42"}, 129.0)
```

`Track` records the value in every running experiment that has the metric. The context must hold the unit attribute of the experiment, for example `userId`. For a `conversion` metric the number is ignored.

- The SDK sends events every 10 s, when 500 events wait, and on `Close`.
- At most 10,000 events wait. The SDK drops further events and reports the number to `OnError`, at most once a minute.
- The SDK remembers the last 10,000 exposed units and sends each exposure once.
- A failed batch is sent again with the same id for up to 30 minutes. A 4xx answer other than 408 and 429 drops the batch.
- Units longer than 128 bytes, and values that are not a number or above 1e12 in absolute value, are ignored without an error.
- The key must be a server key.
