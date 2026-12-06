# Monitoring dashboard: design

Status: proposed, 2026-12-06. Branch `feat/pipelines`.

## 1. Intent

The user wants a dashboard that shows metrics and monitors the performance of pods. It lives in Bullship next to pipelines, so a deploy and its effect are on one screen.

## 2. Decisions

| # | Decision | Made by |
|---|---|---|
| M1 | Data comes from Prometheus (history) and the Kubernetes pods API (current state). | user |
| M2 | Without Prometheus, the dashboard shows the pod table from the API and says that charts need Prometheus. | builder call |
| M3 | The server runs a fixed set of PromQL queries. The browser never sends PromQL. | builder call: no query injection, smaller attack surface |
| M4 | Chart library: LayerChart (Svelte 5 native, D3-based). Exact version at least 14 days old. | builder call: "modern library" |
| M5 | Release markers: the time of each `promote` release is drawn on the charts. This joins deploys and metrics. | builder call: the differentiator |
| M6 | Admin key only, like every pipeline route. | builder call |

## 3. Configuration

| Variable | Default | Meaning |
|---|---|---|
| `BULLSHIP_PROMETHEUS_URL` | none | Prometheus base URL, e.g. `http://prometheus-server.monitoring.svc`. `http` and `https` only. |
| `BULLSHIP_MONITOR_NAMESPACES` | `BULLSHIP_STEP_NAMESPACE` | Comma-separated namespaces the dashboard may show. A request for another namespace gets 403. |

Chart: `monitoring.prometheusURL`, `monitoring.namespaces` (default: `pipelines.namespaces`). The pipelines Role per namespace already grants `pods` get/list; a namespace only in `monitoring.namespaces` gets a Role with `pods` get/list only. NetworkPolicy: with `monitoring.prometheusURL` set, egress to its port is allowed.

## 4. API

```
GET /api/monitor/status
  -> {prometheus: bool, kube: bool, namespaces: [string]}
GET /api/monitor/pods?namespace=
  -> [{name, phase, ready: "1/2", restarts, node, started_at, containers: [{name, image, ready, restarts, cpu_request, cpu_limit, memory_request, memory_limit}]}]
GET /api/monitor/series?namespace=&metric=&range=&pod=
  metric: cpu | memory | restarts | network_rx | network_tx
  range: 1h | 6h | 24h | 7d   (step: 30s | 2m | 5m | 30m)
  pod: optional; without it, the top 10 pods by the last value
  -> {unit: "cores"|"bytes"|"count"|"bytes/s", series: [{pod, points: [[unix_ms, value]]}]}
GET /api/monitor/summary?namespace=
  -> {pods, running, not_ready, restarts_24h, cpu_cores, memory_bytes}   (cpu/memory/restarts null without Prometheus)
```

CPU and memory requests and limits in `/pods` are numbers: cores and bytes (parsed from Kubernetes quantities), null when not set.

Queries (namespace and pod are label values, escaped for PromQL string literals; `pod` must match `^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`, namespace must be in the allowed list):

| metric | PromQL |
|---|---|
| cpu | `sum by (pod) (rate(container_cpu_usage_seconds_total{namespace="NS",container!="",pod=~"POD"}[5m]))` |
| memory | `sum by (pod) (container_memory_working_set_bytes{namespace="NS",container!="",pod=~"POD"})` |
| restarts | `sum by (pod) (kube_pod_container_status_restarts_total{namespace="NS",pod=~"POD"})` |
| network_rx | `sum by (pod) (rate(container_network_receive_bytes_total{namespace="NS",pod=~"POD"}[5m]))` |
| network_tx | `sum by (pod) (rate(container_network_transmit_bytes_total{namespace="NS",pod=~"POD"}[5m]))` |

`POD` is `.+` or the regex-escaped exact pod name. Top 10: `topk(10, <query>)` at the end of the range picks the pods, then `query_range` runs for those pods. Prometheus timeout 10 s; response body limit 8 MiB.

## 5. UI

Menu section "Monitoring" with one page.
- Header: namespace select, range select (1h, 6h, 24h, 7d), auto-refresh every 30 s (pauses when the tab is hidden).
- Summary tiles: pods (running / total), not ready, restarts in 24 h, CPU cores, memory.
- Charts (LayerChart, one per metric: CPU, memory, network rx/tx, restarts): one line per pod, shared tooltip, legend toggles, release markers from `GET /api/releases` as vertical rules with the version label.
- Pod table: name, phase, ready, restarts, node, age, CPU and memory vs request/limit as small bars. Click a pod: the charts filter to that pod.
- Empty and error states: no Prometheus → a notice and the table only; no Kubernetes → a notice.
- Uses the existing tokens of `web/src/app.css`, dark and light.

## 6. Non-goals

Alerting, arbitrary PromQL, logs, a nodes view, multi-cluster.
