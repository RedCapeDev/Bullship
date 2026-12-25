---
title: Insights
description: "Flag evaluation counts, connected clients and stale flags in Bullship, and how SDKs report usage."
---

# Insights

Insights shows how often each flag is evaluated, which clients connect and which flags are stale. The Insights page of the UI and the routes below show the same data.

## What Bullship counts

| Source | Counted as |
|---|---|
| `POST /api/environments/{env}/evaluate/{key}` | One count for the flag, with the evaluation reason |
| `POST /api/environments/{env}/evaluate` | One count for each returned flag |
| A snapshot sent on `GET /api/environments/{env}/stream` | One count for each flag, with the reason `stream` |
| [OFREP](../sdks/openfeature.md) requests | One count for each evaluated flag, also when the answer is 304 |
| `POST /api/metrics` | The counts that the SDK reports |

- Only server and client keys count. A request with an admin key, such as a test in the UI, does not.
- The server cannot see which flags a stream client reads. Therefore `stream` counts are left out of totals, series and sparklines.
- The Go SDK evaluates in your process and reports its counts to `POST /api/metrics`. See the [Go SDK](../sdks/go.md). Other SDKs do not report counts.
- Reasons are listed in [evaluation](../reference/evaluation.md).

## Storage and retention of counts

- The server adds counts in memory and writes them every 60 seconds, in hourly buckets (UTC). A new count shows up after the next write. A crash loses at most 60 seconds of counts.
- Every hour, hourly counts older than 30 days become daily counts. Daily counts older than 400 days are deleted.
- Deleting a flag or an environment deletes its counts.
- When more than 200000 combinations of environment, flag and reason are in memory, further reasons are counted as `other`.

## Report usage from your own client

`POST /api/metrics` takes counts from a client that evaluates locally. It needs a server key. An admin key gets 403. See [the protocol](../sdks/protocol.md).

```bash
curl -X POST "$BULLSHIP_URL/api/metrics" \
  -H "Authorization: Bearer $SERVER_KEY" \
  -d '{"buckets":[{"flag":"new-checkout","reason":"default","count":5}]}'
```

| Field | Rule |
|---|---|
| `buckets` | At most 1000 |
| `flag` | A flag key. Flags that the key cannot read are ignored |
| `reason` | `default`, `disabled`, `rule:N` or `rule:N:variant:M` |
| `count` | 1 to 1000000000 |

The response is 204 with no body. An invalid bucket returns 400 and none of the batch is counted. The counts belong to the environment of the key and to the time they are written.

## Usage of one flag

```bash
curl "$BULLSHIP_URL/api/insights/flags/new-checkout?from=2026-12-24T19:00:00Z" \
  -H "Authorization: Bearer $TOKEN"
```

```json
{"flag":"new-checkout","from":"2026-12-24T19:00:00Z","to":"2026-12-24T19:28:46.75906864Z","granularity":"hour","total":6,"series":[{"t":"2026-12-24T19:00:00Z","count":6}],"envs":{"production":6},"reasons":{"default":5,"disabled":1}}
```

| Query parameter | Default |
|---|---|
| `from` | `to` minus 24 hours |
| `to` | Now |

Times are RFC 3339. `granularity` is `hour` when the range is at most 7 days and `from` is within the last 30 days, otherwise `day`. `series` includes empty buckets. A range of more than 400 days, or `from` after `to`, returns 400. An unknown or invisible flag returns 404.

![Insights page with the evaluations of new-checkout in 24 hours and one connected client](../assets/screenshots/insights.png)

## Sparklines

`GET /api/insights/sparklines?days=7` returns daily counts for each flag, oldest first. `days` is 1 to 30, default 7. Flags without counts are left out.

```json
{"new-checkout":[0,0,6]}
```

## Connected clients

`GET /api/insights/clients` lists the clients that used a server or client key in the last 24 hours, most recent first.

```json
[{"key_id":"a39b6d41f2a619ab","app":"checkout","sdk":"curl/8.5.0","last_seen":"2026-12-24T19:27:45.575331797Z","requests_last_hour":1,"instances":1}]
```

| Field | Source |
|---|---|
| `key_id` | The API key |
| `app` | `X-Bullship-App` header |
| `sdk` | `User-Agent` header |
| `instances` | Distinct values of the `X-Bullship-Instance` header |
| `requests_last_hour` | Requests in the last 60 minutes. Stream heartbeats update `last_seen` only |

A client is one combination of key, app and SDK. Header values are cut at 64 bytes. The list is in memory only and is empty after a restart. Limits: 10000 clients, 1000 instances for each client, 100000 instances in total.

## Stale flags

A flag is stale when its `remove_by` date has passed in UTC, or when it is older than `stale_after_days` and `unused` or `constant` for that period.

| `kind` | Meaning |
|---|---|
| `unused` | No evaluation and no stream delivery |
| `constant` | Evaluations gave only the reasons `default` or `disabled`, and the default is the same in every environment. A flag delivered on a stream is not `constant` if an enabled environment has rules for it |
| `overdue` | The `remove_by` date has passed and the flag is neither `unused` nor `constant` |

A flag with the [purpose](flags.md#flags-and-flag-states) `operational` or `permission` is meant to stay, so the list shows it only after its `remove_by` date.

```bash
curl "$BULLSHIP_URL/api/insights/stale" -H "Authorization: Bearer $TOKEN"
```

The response is an array of `{"flag", "project", "kind", "last_evaluated", "value", "code_references", "owner", "purpose", "remove_by"}`. The last three are left out when they are not set. `code_references` is the number of places in [scanned code](code-references.md). It is left out when no scan covers the flag, and 0 means that the scanned code does not name it. `last_evaluated` is left out when no evaluation is stored, and leaves out stream deliveries. `value` is the constant default and is present for `constant` only.

Set the period (1 to 400 days, default 30). It needs `user.manage`.

```bash
curl -X PUT "$BULLSHIP_URL/api/settings/stale_after_days" \
  -H "Authorization: Bearer $TOKEN" -d '45'
```

## HTTP API

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /api/insights/flags/{key}` | Management, flag visible | Usage of one flag |
| `GET /api/insights/sparklines` | Management, visible flags only | Daily counts of all flags |
| `GET /api/insights/clients` | Management | Connected clients |
| `GET /api/insights/stale` | Management, visible flags only | Stale flags |
| `POST /api/metrics` | Server key | Report counts |

A management caller is a user or a caller with an admin key, see [access control](access-control.md).
