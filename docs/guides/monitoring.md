---
title: Monitoring
description: What the Monitoring page shows, what it needs from Kubernetes and Prometheus, and the HTTP API behind it.
---

# Monitoring

The Monitoring page is the **Dashboard** entry of the UI menu. It shows the pods of one namespace, Prometheus history for them, and the recent activity of flags and pipelines. It refreshes every 30 seconds while the browser tab is visible.

## What the Monitoring page shows

| Part | Content | Needs |
|---|---|---|
| Cluster tiles | pods running, pods not ready, restarts in 24 hours, CPU cores and memory in use | Kubernetes; the last three need Prometheus |
| History charts | CPU, memory, network received, network sent, restarts; ranges `1h`, `6h`, `24h`, `7d`; markers at each [release](pipelines.md#promote) | Prometheus |
| Pods table | phase, ready containers, restarts, node, age, CPU and memory against requests and limits | Kubernetes |
| Flags, activity and runs | flag counts, recent events, run results, latest release | the Bullship database |

Without a selected pod, the charts show the 10 pods with the highest current value of each metric. Select a pod in the table to show only that pod.

![Dashboard with run status, the latest release and CPU and memory charts](../assets/screenshots/dashboard.png)

## Set up monitoring

With the Helm chart, set the namespaces and the Prometheus URL. See [monitoring values](../reference/helm-chart.md#monitoring-values).

```yaml
monitoring:
  prometheusURL: http://prometheus-server.monitoring.svc
  namespaces: [shop]
```

Outside the chart, set [`BULLSHIP_PROMETHEUS_URL` and `BULLSHIP_MONITOR_NAMESPACES`](../reference/configuration.md#pipelines-and-monitoring). The server needs `get` and `list` on `pods` in each monitored namespace.

The server sends no credentials to Prometheus and does not follow its redirects. The charts use these metrics:

| Metric | Prometheus series |
|---|---|
| `cpu` | `container_cpu_usage_seconds_total` |
| `memory` | `container_memory_working_set_bytes` |
| `network_rx` | `container_network_receive_bytes_total` |
| `network_tx` | `container_network_transmit_bytes_total` |
| `restarts` | `kube_pod_container_status_restarts_total` (kube-state-metrics) |

The server runs a fixed set of queries. A caller cannot send PromQL.

## HTTP API

All monitoring routes need admin access: the admin token, an admin key without a service account, or a user or service account with the root role `admin`. All other callers get 403.

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /api/monitor/status` | admin | Which backends are configured, and the monitored namespaces. |
| `GET /api/monitor/pods` | admin | Pods of a namespace. |
| `GET /api/monitor/series` | admin | Time series of one metric. |
| `GET /api/monitor/summary` | admin | Totals of a namespace. |

The last three need the query `namespace`. A namespace that is missing or not monitored returns 403. A backend that does not answer returns 502 with `kubernetes unavailable` or `prometheus unavailable`. The summary returns 502 only when all configured backends fail.

### Read the monitoring status

```bash
curl -H "Authorization: Bearer $TOKEN" "$BULLSHIP_URL/api/monitor/status"
```

```json
{"prometheus":false,"kube":false,"namespaces":["default"]}
```

### List pods

```bash
curl -H "Authorization: Bearer $TOKEN" "$BULLSHIP_URL/api/monitor/pods?namespace=shop"
```

```json
[{"name":"api-7d9f","phase":"Running","ready":"1/1","restarts":0,"node":"node-1","started_at":"2026-12-24T10:00:00Z",
  "containers":[{"name":"api","image":"ghcr.io/acme/api:1.4.0","ready":true,"restarts":0,"cpu_request":0.1,"cpu_limit":null,"memory_request":67108864,"memory_limit":134217728}]}]
```

CPU values are cores and memory values are bytes. A value that is not set is `null`. Without a Kubernetes client the response is `[]`.

### Read a metric series

| Query | Required | Values |
|---|---|---|
| `namespace` | yes | A monitored namespace. |
| `metric` | yes | `cpu`, `memory`, `restarts`, `network_rx`, `network_tx` |
| `range` | yes | `1h` (step 30 s), `6h` (2 min), `24h` (5 min), `7d` (30 min) |
| `pod` | no | One pod name. Without it, the top 10 pods. |

An invalid value returns 400.

```bash
curl -H "Authorization: Bearer $TOKEN" "$BULLSHIP_URL/api/monitor/series?namespace=shop&metric=cpu&range=1h"
```

```json
{"unit":"cores","series":[{"pod":"api-7d9f","points":[[1798140000000,0.02],[1798140030000,0.03]]}]}
```

A point is a Unix time in milliseconds and a value. The unit is `cores`, `bytes`, `count` or `bytes/s`. Without Prometheus, `series` is empty.

### Read the summary

```bash
curl -H "Authorization: Bearer $TOKEN" "$BULLSHIP_URL/api/monitor/summary?namespace=shop"
```

```json
{"pods":3,"running":3,"not_ready":0,"restarts_24h":1,"cpu_cores":0.12,"memory_bytes":201326592}
```

`not_ready` counts pods, other than succeeded ones, with a container that is not ready. The pod fields are `null` without Kubernetes. The other three are `null` without Prometheus.
