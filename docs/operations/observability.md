---
title: Observability
description: The health probes, Prometheus metrics and JSON log lines of the Bullship server, and what to alert on.
---

# Observability

## Probes

| Route | Answers | Use |
|---|---|---|
| `GET /livez` | 200 `ok` while the process serves HTTP | liveness |
| `GET /readyz` | 200 `ok` while the process serves HTTP | startup, readiness, health checks |

Both routes need no authentication, read nothing from disk, and are not counted in metrics or logs. The server loads its data before it listens, so `/readyz` does not answer before the data is ready.

```bash
curl "$BULLSHIP_URL/readyz"
```

The image has a Docker `HEALTHCHECK` that runs [`bullship healthcheck`](../reference/cli.md#bullship-healthcheck).

## Prometheus metrics

Set `BULLSHIP_METRICS_ADDR`, for example `:9090`. The listener has no authentication and serves the metrics on every path, including `/metrics`. The Helm chart sets `:9090` and can create a [ServiceMonitor](../reference/helm-chart.md#extension-values).

```bash
curl http://localhost:9090/metrics
```

| Metric | Type | Meaning |
|---|---|---|
| `bullship_build_info` | gauge, label `version` | Always 1. |
| `process_start_time_seconds` | gauge | Start time of the server, Unix seconds. |
| `bullship_stream_clients` | gauge | Open streams now. |
| `bullship_stream_clients_max` | gauge | The stream cap. `0` means no cap. |
| `bullship_http_requests_total` | counter, label `code` | Finished requests by status code, without probes. |
| `bullship_background_runs_total` | counter, labels `work`, `result` | Work outside a request, by result `ok` or `failed`. |

Alert when `bullship_stream_clients` comes near `bullship_stream_clients_max`.

### Background work

Nobody waits for the answer of this work, so alert on its failures. Webhooks wait up to 15 minutes between attempts, so use a longer window:

```promql
increase(bullship_background_runs_total{result="failed"}[30m]) > 0
```

| `work` | Counts | `failed` means |
|---|---|---|
| `action_set` | Runs of [action sets](../guides/signals.md) | At least one action failed, or the database had an error |
| `cr.apply` | [Scheduled change requests](../guides/change-requests.md) at their time | The request ended in `conflict` or `failed`, so the flags did not change, or it had an internal error |
| `release.advance` | Timed steps of [release plans](../guides/release-templates.md) | The step was refused and the plan is paused, or it had an internal error |
| `webhook` | Delivery attempts of [webhooks](../guides/webhooks.md), without tests | The receiver did not accept the events, or there was an internal error. Bullship tries again until it [disables the webhook](../guides/webhooks.md#delivery-and-retries). The counter then stays the same |
| `audit.purge`, `experiments.purge`, `insights.flush`, `insights.rollup`, `logs.purge` | Regular tasks | The task had an error. It runs again at its next time |

The counters start at 0 with the server. The log and the [audit events](../guides/audit.md) name the action set, request, plan or webhook.

## Logs

The server writes JSON lines to stdout. Set the level with `BULLSHIP_LOG_LEVEL`.

### Request lines

Each finished request writes a line with `"msg":"request"` and the fields `method`, `route`, `status`, `ms` and `key_id`. The line holds the route pattern, never the URL, because a stream URL can hold `?key=`. A tool call of the [MCP server](../guides/mcp.md) writes a second line for the API request behind it, with `via` set to `mcp`. Metrics do not count that inner request.

| Status | Level |
|---|---|
| 401, 403, 503 | `warn` |
| other 500 and above | `error` |
| all others | `debug` |

At the default level `info`, the log shows only failures, refused credentials and streams refused at the cap.

### Audit lines

A successful request that is not a `GET`, on an admin route, writes one more line at `info`:

```json
{"time":"2026-12-24T19:27:38.99155704Z","level":"INFO","msg":"audit","key_id":"env-token","key_name":"BULLSHIP_ADMIN_TOKEN","method":"PUT","route":"PUT /api/flags/{key}","path":"/api/flags/new-checkout","status":200,"remote":"127.0.0.1:48912"}
```

`remote` is the address of the direct peer, so behind a proxy it is the proxy. The line never holds a token. The queryable history is in [audit events](../guides/audit.md).

## Signals to watch

| Symptom | Where it shows |
|---|---|
| Wrong or revoked key in an application | request lines with status 401 or 403 |
| Stream cap reached | request lines with status 503; `bullship_stream_clients` |
| Scheduled change, action set or webhook delivery failed | `bullship_background_runs_total{result="failed"}` |
| Server fault | lines at level `error`; `bullship_http_requests_total{code="500"}` |
| Pipeline Kubernetes access missing | warning `kubernetes unavailable` at start |
| Prometheus or Kubernetes not answering the Monitoring page | warning `monitor backend failed` |
