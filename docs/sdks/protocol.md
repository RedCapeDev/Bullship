---
title: SDK wire protocol
description: "The HTTP and server-sent events protocol a Bullship client uses: evaluate, stream, config, retries, metrics and experiment events."
---

# SDK wire protocol

This page specifies what a Bullship client sends and receives. Use it to write a client in a language that has no [Bullship SDK](index.md). API conventions that apply to all routes are in the [API reference](../reference/api.md).

## Choose remote or local evaluation in a client

A Bullship client evaluates flags in one of two ways.

| Mode | Endpoints | Key type | The client receives | The client must implement |
|---|---|---|---|---|
| Remote evaluation | `evaluate`, `stream` | client, server or admin | values for one context | nothing |
| Local evaluation | `config`, `config/stream` | server or admin | rules and segments | the [evaluation rules](../reference/evaluation.md), including bucketing |

Use a client key in browsers and mobile applications. A client key is visible to users. A server key reads the rules, which can contain attribute values that you do not want to publish.

## SDK endpoints

| Method and path | Key types | Purpose |
|---|---|---|
| `POST /api/environments/{env}/evaluate/{key}` | client, server, admin | Evaluate one flag |
| `POST /api/environments/{env}/evaluate` | client, server, admin | Evaluate all flags |
| `GET /api/environments/{env}/stream` | client, server, admin | Stream evaluated flags |
| `GET /api/environments/{env}/config` | server, admin | Read the environment config |
| `GET /api/environments/{env}/config/stream` | server, admin | Stream the environment config |
| `POST /api/metrics` | server | Report evaluation counts |
| `POST /api/experiment-events` | server | Report experiment exposures and values |

## Authentication of SDK requests

Send `Authorization: Bearer <key>`. How to create keys is in [access control](../guides/access-control.md).

- A server key and a client key belong to one environment. A request with such a key for another environment returns 403, also when that environment does not exist.
- A key can be limited to a list of projects. Responses then contain only the flags of those projects, and the config contains only the segments that those flags use.
- The two stream routes also accept `?key=<client key>` instead of the header, for browser `EventSource`. A server key or an admin key in `?key=` returns 401.

A URL ends up in proxy logs. Use the header where the client can set one.

## Identity headers of an SDK

Identity headers feed the connected clients list in [insights](../guides/insights.md). The server records them for requests made with a server key or a client key. All are optional. The SDKs send `User-Agent` and `X-Bullship-Instance`. The TypeScript SDK sets these headers only in Node. In a browser it leaves `User-Agent` to the browser and omits the instance ID. Only the Go SDK has an option for `X-Bullship-App`.

| Header | Meaning | Stored length |
|---|---|---|
| `User-Agent` | SDK name and version, for example `bullship-go/0.3.0` | first 64 bytes |
| `X-Bullship-App` | name of your application | first 64 bytes |
| `X-Bullship-Instance` | random ID of one client; the SDKs send 16 hex characters | first 64 bytes |

## Context and its encoding

A context is a JSON object of user attributes, for example `{"userId":"42","country":"PL"}`. Rules compare attributes by JSON type, so the number `42` and the string `"42"` are different values.

| Request | Where the context goes | Size limit |
|---|---|---|
| `POST .../evaluate` and `POST .../evaluate/{key}` | request body; an empty body means no attributes | 1 MiB |
| `GET .../stream` | `Bullship-Context` header: standard Base64 (with padding) of the UTF-8 JSON | 8192 bytes of decoded JSON |
| `GET .../stream` from `EventSource` | `?context=` query parameter: URL-encoded JSON | 8192 bytes of decoded JSON |

The header wins when a stream request has both. A stream returns 400 when the header is not Base64, the context is not a JSON object, or the context is larger than the limit.

## Evaluate flags with one request

Evaluate all flags:

```bash
curl -X POST "$BULLSHIP_URL/api/environments/production/evaluate" \
  -H "Authorization: Bearer $BULLSHIP_CLIENT_KEY" \
  -d '{"userId":"42","country":"PL"}'
```

```json
{"new-checkout":true}
```

Each value is the JSON value of the flag: boolean, string, number, object, array or null.

Evaluate one flag:

```bash
curl -X POST "$BULLSHIP_URL/api/environments/production/evaluate/new-checkout" \
  -H "Authorization: Bearer $BULLSHIP_CLIENT_KEY" \
  -d '{"userId":"42","country":"PL"}'
```

```json
{"key":"new-checkout","value":true,"reason":"rule:0"}
```

The `reason` is `disabled`, `default`, `rule:N` or `rule:N:variant:M`, with zero-based indexes. The evaluate-one endpoint returns 404 when the flag does not exist or the key cannot see it, and 400 when the flag key or environment key is not 1 to 64 characters of `a-z`, `0-9`, `.`, `_` and `-`.

## Read the environment config

```bash
curl "$BULLSHIP_URL/api/environments/production/config" \
  -H "Authorization: Bearer $BULLSHIP_SERVER_KEY"
```

```json
{"version":4,"flags":{"new-checkout":{"key":"new-checkout","description":"New checkout","enabled":true,"default":false,"rules":[{"conditions":[{"attr":"country","op":"eq","value":"PL"}],"value":true}]}},"segments":{}}
```

| Field | Type | Meaning |
|---|---|---|
| `version` | integer | grows with each change while one server process runs; a restart can lower it, so do not reject a lower number |
| `flags` | object | flag key to flag |
| `flags.*.key`, `flags.*.description` | string | |
| `flags.*.enabled` | boolean | |
| `flags.*.default` | any JSON | served when the flag is disabled or no rule matches |
| `flags.*.rules` | array | the first matching rule wins |
| `flags.*.experiment` | object, optional | present while an experiment runs on the flag: `key`, `rule` (index), `unit_attr`, `metrics` (array of metric keys) |
| `segments` | object | segment key to `{"key": ..., "conditions": [...]}` |

A rule has `conditions` (array of `attr`, `op`, `value`), and optionally `segments` (array of segment keys), `value`, `rollout` (`percent`, `stickiness`) and `variants` (array of `value`, `weight`). Their meaning is in the [evaluation reference](../reference/evaluation.md).

## Stream events and heartbeats

A Bullship stream is a `text/event-stream` response to a `GET` request. It stays open.

| Stream | Event name | `data` |
|---|---|---|
| `.../stream` | `flags` | the same object as the response of evaluate all |
| `.../stream` with `Bullship-Experiments: 1` and a server key | `experiments`, before each `flags` event | [experiment assignments](#experiment-assignments-on-the-flag-stream) |
| `.../config/stream` | `config` | the same object as the config response |

```text
event: flags
data: {"new-checkout":true}

: ping

```

- A client ignores event names it does not know.
- The server sends one event when the stream opens, then one after each change.
- Each event holds the full state. There are no partial updates, event IDs or `Last-Event-ID` resume.
- `data` is one line. A blank line ends the event.
- The server skips an event whose bytes equal the previous one. A `flags` stream is silent after a change that does not alter any value for its context. A `config` event carries `version`, so it differs after each change.
- The server sends the comment `: ping` every 25 seconds. Treat any received line as a sign of life.
- The server drops a client that does not accept a write within 10 seconds.
- The server ends streams when an API key is revoked (all streams), when the environment of the stream is deleted, and on shutdown. Reconnect.

### Experiment assignments on the flag stream

A server-side client sends the request header `Bullship-Experiments: 1` on `GET .../stream` to learn which running experiments cover its context. The server ignores the header unless the key is a server key. Each snapshot then starts with an `experiments` event that maps flag keys to assignments:

```text
event: experiments
data: {"checkout-button":{"experiment":"checkout-button","unit":"42","variant":1,"metrics":["purchase"]}}

event: flags
data: {"checkout-button":"green"}

```

The object is empty when no running experiment covers the context. `variant` is the zero-based variant index. Apply the assignments together with the next `flags` event, so that a value is never reported with the variant of another snapshot. Use the assignment to [report experiment events](#report-experiment-events) when the application reads the flag.

A response over HTTP/1.1 uses chunked transfer encoding. The client's HTTP layer must decode it.

## Status codes and retries of an SDK request

Errors are plain text, for example `forbidden: key bound to environment production`.

| Status | When | Retry |
|---|---|---|
| 200 | success | |
| 204 | metrics or experiment events accepted | |
| 400 | invalid context, key, body, metric bucket or event; body larger than 1 MiB | no, the same request fails again |
| 401 | missing, unknown or revoked key; a key type that `?key=` does not take | no |
| 403 | wrong key type for the route, or a key of another environment | no |
| 404 | environment or flag not found. For a missing environment, only an admin key, or a static server or client key that names it, gets this | yes for streams and config |
| 431 | request headers larger than about 32 KiB | no |
| 500 | server error | yes |
| 503 | the server has no free stream; the response has `Retry-After: 5` (seconds) | yes, after `Retry-After` |
| other 5xx, connection errors | a restart or a proxy | yes |

The stream limit is the `BULLSHIP_MAX_STREAMS` setting, default 1000, in the [configuration reference](../reference/configuration.md). It applies to both stream routes together. `evaluate` and `config` requests do not count.

## Behaviour a client needs

- Keep the last values or config when a request or stream fails.
- Reconnect with a random delay that grows after each failure, so that clients do not return at the same moment after a server restart. The Go and TypeScript SDKs wait between 0 and min(30 s, 1 s times 2 to the power of the attempt).
- Reset the attempt counter after a received event.
- Replace a stream that sends nothing for 50 seconds (two heartbeats). A NAT or proxy can drop a connection without a reset.
- Stop on 401 and 403, or report them. They do not fix themselves.
- Limit the size of one event. The Bullship SDKs use 16 MiB (16 million characters in some).
- If a proxy blocks streams, poll `GET .../config` or `POST .../evaluate`.
- Do not follow a redirect to another origin with the `Authorization` header.

## Report evaluation counts

`POST /api/metrics` is for clients that evaluate locally. The server counts evaluations from `evaluate` and `stream` requests itself, so a remote-evaluation client must not post them. Only a server key is accepted. An admin key returns 403. The environment is that of the key.

```bash
curl -X POST "$BULLSHIP_URL/api/metrics" \
  -H "Authorization: Bearer $BULLSHIP_SERVER_KEY" \
  -H "X-Bullship-App: checkout" \
  -H "X-Bullship-Instance: a1b2c3d4e5f60718" \
  -d '{"buckets":[{"flag":"new-checkout","reason":"rule:0","count":12}]}'
```

| Field | Type | Required | Limits |
|---|---|---|---|
| `buckets` | array | no | at most 1000 |
| `buckets[].flag` | string | yes | a valid flag key |
| `buckets[].reason` | string | yes | `default`, `disabled`, `rule:N` or `rule:N:variant:M`, N and M of 1 to 4 digits |
| `buckets[].count` | integer | yes | 1 to 1000000000; the number since the previous report |

The response is 204 with no body. The server ignores buckets for flags that the key cannot see. One invalid bucket returns 400 and the server records nothing from that request. When a report fails with a retryable status, add its counts to the next report.

## Report experiment events

`POST /api/experiment-events` records exposures and metric values for [experiments](../guides/experiments.md). Only a server key is accepted. The Go SDK, and the other SDKs with the option `experiments`, send these events. Other clients post them.

```bash
curl -X POST "$BULLSHIP_URL/api/experiment-events" \
  -H "Authorization: Bearer $BULLSHIP_SERVER_KEY" \
  -d '{"id":"0123456789abcdef0123456789abcdef","exposures":[{"experiment":"checkout-button","unit":"42","variant":1,"at":1798140000000}],"values":[{"experiment":"checkout-button","metric":"purchase","unit":"42","value":1,"at":1798140001000}]}'
```

| Field | Type | Required | Limits |
|---|---|---|---|
| `id` | string | yes | 32 lowercase hex characters; random for each new batch |
| `exposures` | array | no | `exposures` and `values` hold at most 1000 events together |
| `exposures[].experiment` | string | yes | experiment key |
| `exposures[].unit` | string | yes | 1 to 128 bytes; the value of the context attribute `unit_attr` |
| `exposures[].variant` | integer | yes | 0 to 9; zero-based index of the variant that the unit got |
| `exposures[].at` | integer | yes | Unix time in milliseconds, greater than 0 |
| `values` | array | no | |
| `values[].experiment`, `values[].unit`, `values[].at` | | yes | as for exposures |
| `values[].metric` | string | yes | metric key of the experiment |
| `values[].value` | number | yes | absolute value at most 1e12 |

The response is 204 with no body. An invalid field returns 400 and the server records nothing from the batch.

- Retry a failed batch with the same `id`. The server applies an `id` once per environment and remembers it for at least 1 hour.
- The server drops, without an error, events of an experiment that does not exist, is not running, is in another environment or belongs to a project outside the key, and values of an unknown metric.
- The `variant` of an exposure must be the one the server computes for the unit. The server counts a different one as mismatched and does not count the exposure.
- The server moves an `at` older than 1 hour, or in the future, into that window.
- A value of a unit with no exposure waits up to about 10 minutes for the exposure. The server ignores a value dated before the exposure.

With remote evaluation, the [assignments on the flag stream](#experiment-assignments-on-the-flag-stream) or the `reason` of the evaluate-one response (`rule:N:variant:M`) give the variant index. With local evaluation, `flags.*.experiment` names the rule and the unit attribute.

## Browser access (CORS)

The server sends CORS headers only on the `evaluate` routes and on `GET .../stream`, and only to origins listed in `BULLSHIP_CORS_ORIGINS`. It allows the request headers `Authorization`, `Content-Type`, `Bullship-Context`, `X-Bullship-App` and `X-Bullship-Instance`, and exposes `Retry-After`. The config routes, metrics and experiment events have no CORS headers.
