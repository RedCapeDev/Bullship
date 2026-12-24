<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-white-text.svg">
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/logo-dark-text.svg">
  <img src="docs/assets/logo-dark-text.svg" alt="Bullship" width="420">
</picture>

**Feature flags and deployment pipelines in one light, self-hosted binary.**<br>
Built for Kubernetes. Runs from a Helm chart. Stores everything in one SQLite file.

[![License](https://img.shields.io/badge/license-Apache--2.0-f04e22?style=for-the-badge)](LICENSE)
[![Go](https://img.shields.io/badge/Go-server%20%26%20SDK-368ea5?style=for-the-badge&logo=go&logoColor=white)](sdk/go)
[![TypeScript](https://img.shields.io/badge/TypeScript-SDK-1f5470?style=for-the-badge&logo=typescript&logoColor=white)](sdk/js)
[![Helm](https://img.shields.io/badge/Helm-chart-ee7b2a?style=for-the-badge&logo=helm&logoColor=white)](charts/bullship)
[![Kubernetes](https://img.shields.io/badge/Pod%20Security-restricted-15273f?style=for-the-badge&logo=kubernetes&logoColor=white)](charts/bullship/values.yaml)

[Install](#install-on-kubernetes) ·
[Docker](#run-with-docker) ·
[Configuration](#configuration) ·
[SDKs](#use-the-sdks) ·
[How it works](#how-it-works) ·
[Operations](docs/operations.md)

</div>

---

## Why Bullship

Most flag services want a database, a cache and a queue. Bullship wants a
volume. One pod holds every flag in memory, serves every read from there, and
pushes each change to your SDKs the moment it is saved.

| | |
|---|---|
| 🚩 **Flags, environments, projects, targeting rules** | Edit them in the web UI or through the API. |
| ⚡ **Instant updates** | SDKs get each change over a stream (server-sent events), with no polling. |
| 🧠 **Eight SDKs** | **Go** evaluates the full config locally; TypeScript, Python, Java, .NET, Rust, PHP and Ruby receive evaluated flags for one context. |
| 📦 **One binary, one SQLite file** | No database server, no cache, no queue. The image is about 25 MB, runs as non-root, on a read-only root filesystem. |
| ☸️ **Kubernetes-native** | Passes Pod Security "restricted". No CRDs, no cluster-scoped objects. Works as a subchart. API keys come from Secrets, so an install needs no click in the UI. |
| 🚢 **Pipelines** | Compose deployment pipelines from blocks on a canvas. They run as Kubernetes Jobs and can export to Git. |
| 📈 **Monitoring** | Pod table and Prometheus charts in the same UI, and `metric_gate` blocks to stop a rollout on a bad metric. |
| 🔐 **Audit and keys** | Admin and per-environment API keys, and one audit line for each change by an admin. |

```mermaid
flowchart LR
  UI["Web UI / API"] -->|write| DB[("SQLite<br>on a volume")]
  UI --> MEM["Bullship pod<br>flags in memory"]
  DB --- MEM
  MEM -- "SSE stream" --> GO["Go SDK<br>evaluates in process"]
  MEM -- "SSE stream" --> TS["TypeScript SDK<br>evaluated flags per user"]
```

## Install on Kubernetes

```bash
kubectl create secret generic bullship-admin --from-literal=admin-token=$(openssl rand -hex 32)
```

```bash
helm install bullship oci://ghcr.io/bullship-industries/charts/bullship --version 0.1.0 --set auth.existingSecret=bullship-admin
```

The output tells you how to open the UI and get the admin token. Every value is
described in [`charts/bullship/values.yaml`](charts/bullship/values.yaml).
Pipelines: set `pipelines.enabled=true` and list the namespaces in
`pipelines.namespaces`. The chart then creates a Role and a RoleBinding for
Jobs in each namespace. With `pipelines.gitExport.enabled`, a CronJob pushes
all pipelines to a Git repository. Its Secret needs the keys `api-key` (an
admin API key) and `git-token`. The repository needs at least one commit on
the branch. When both `networkPolicy.enabled` and `pipelines.enabled` are set, the chart
allows egress on TCP 443 and 6443 for the Kubernetes API, and on port 53 for DNS. Pipeline blocks `http` and `metric_gate` that
call other ports need `networkPolicy.extraEgress`.

Backups, restores, upgrades and API keys from Secrets are in
[`docs/operations.md`](docs/operations.md).

### Pipelines usage

- Block params may use `${param.NAME}`, `${run.id}` and `${steps.NODE.output.KEY}`.
- The text of a `script` block is never expanded. Run params reach the script as env `BS_PARAM_<NAME>`, for example `echo "$BS_PARAM_TAG"`.
- Preview shows the plan: blocks that run, skipped blocks with the reason, and the image and command of each container block.

**Warning:** the params of `http` and `metric_gate` blocks are stored in plain
text. They appear in the audit log and in the Git export. Do not put tokens in
them, for example a webhook URL with a token. Use a proxy that reads the token
from a Kubernetes Secret, or a `container` step with `secret_env`.

## Run with Docker

```bash
openssl rand -hex 32 > admin-token
```

```bash
docker run --rm -p 127.0.0.1:8080:8080 -v bullship-data:/data \
  -v "$PWD/admin-token:/run/secrets/admin-token:ro" \
  -e BULLSHIP_ADMIN_TOKEN_FILE=/run/secrets/admin-token \
  ghcr.io/bullship-industries/bullship:0.1.0
```

Open http://localhost:8080 and sign in with the token in `admin-token`.

## Configuration

The server reads environment variables only. A value it cannot use stops it at
start, with a message that says why.

Bullship seeds `admin`, `editor` and `viewer` root roles. Custom root roles and
project roles can be managed in **Admin → Roles & groups**. Projects can be open
(readable by all authenticated users), protected (readable by all, writable by
members), or private (visible only to members and admins). Project access is
granted to users, groups, or service accounts. OIDC group membership is synced
at login from the configured groups claim.

Audit retention is configured through `PUT /api/settings/audit_retention_days`:
the default is 365 days, and `0` keeps audit and login events indefinitely. The first
start after an upgrade from 0.1.0 already removes older events, so back up the
database first if you need them.
Audit events can be filtered at `GET /api/events` and exported as NDJSON from
`GET /api/events/export`.

The Insights page shows how often each flag is evaluated, which clients are
connected and which flags are stale. `PUT /api/settings/stale_after_days` sets
after how many days without a varying result a flag counts as stale: the default
is 30, from 1 to 400.

Signals let an alert switch a flag. On the Signals page an admin creates an
endpoint, which shows its token once, and an action set: filters on the payload,
`enable_flag` or `disable_flag` actions, a service account and a cooldown.
Then point Alertmanager or another webhook at
`POST /api/signals/<endpoint>` with `Authorization: Bearer <token>` and a JSON
object of at most 64 KiB. Action sets do not wait for change requests.
Create the service account with `POST /api/service-accounts`.

Release templates walk a flag through milestones, for example 1%, 10% and 100%.
An admin creates a template on the Release templates page. In the detail panel of
a flag, pick a template per environment and start the release, then advance,
pause, resume or roll back. A milestone with `advance_after` moves on by itself.
Where an environment requires change requests, every milestone waits for its
approval, but a rollback does not. A safeguard names a signal endpoint and pauses
the release, or rolls it back, when a signal arrives. Over the API a safeguard can
also filter the payload. If the flag is changed by other means during a release,
Bullship does not overwrite it: stop the release and start a new one.

| Variable | Default | Meaning |
|---|---|---|
| `BULLSHIP_ADMIN_TOKEN_FILE` | | File with the admin token, 16 characters or more. Required, or `BULLSHIP_ADMIN_TOKEN`, unless the database already has an active admin API key. |
| `BULLSHIP_ADMIN_TOKEN` | | The admin token itself. Use the file in production: a variable shows in the process environment. |
| `BULLSHIP_ADMIN_EMAIL` / `BULLSHIP_ADMIN_PASSWORD` | | Optional first-admin account credentials. Set both together. |
| `BULLSHIP_OIDC_ISSUER` / `BULLSHIP_OIDC_CLIENT_ID` / `BULLSHIP_OIDC_CLIENT_SECRET` / `BULLSHIP_OIDC_REDIRECT_URL` | | Optional OIDC login configuration. Set all four together. |
| `BULLSHIP_OIDC_GROUPS_CLAIM` | `groups` | ID token claim containing OIDC group names for membership synchronization. |
| `BULLSHIP_DB` | `bullship.db` (`/data/bullship.db` in the image) | The SQLite database. |
| `BULLSHIP_ADDR` | `:8080` | Address for the UI, the API and the probes `/livez` and `/readyz`. |
| `BULLSHIP_METRICS_ADDR` | off | Address for Prometheus metrics at `/metrics`, for example `:9090`. It has no authentication. |
| `BULLSHIP_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. Logs are JSON on stdout. At `info`, each change by an admin is one `audit` line. |
| `BULLSHIP_MAX_STREAMS` | `1000` | Open streams allowed at one time. Above it, the server answers 503 with `Retry-After`. `0` means no cap. |
| `BULLSHIP_CORS_ORIGINS` | none | Comma-separated origins that may call the SDK routes from a browser. |
| `BULLSHIP_TRUSTED_PROXIES` | none | Comma-separated proxy CIDRs or IPs trusted to supply `X-Forwarded-For` for audit and login metadata. |
| `BULLSHIP_KEYS` | none | API keys from files, one per line: `<name> <server\|client> <env> <token file> [projects]`. The chart writes it from `staticKeys`. |
| `BULLSHIP_KUBE_API` | in-cluster | URL of the Kubernetes API server, for pipeline steps outside a cluster. In a cluster, the server uses the service account. |
| `BULLSHIP_KUBE_TOKEN_FILE` | in-cluster token | File with the bearer token for `BULLSHIP_KUBE_API`. |
| `BULLSHIP_STEP_SERVICE_ACCOUNT` | namespace default | Service account that pipeline step pods run under. The chart sets it from `pipelines.stepServiceAccount`. |
| `BULLSHIP_STEP_NAMESPACE` | `default` | Namespace where pipeline steps run. The chart sets it to the first of `pipelines.namespaces`. |
| `BULLSHIP_PROMETHEUS_URL` | none | Prometheus base URL for the monitoring charts, `http` or `https` only. Without it, the dashboard shows the pod table only. The chart sets it from `monitoring.prometheusURL`. With `networkPolicy.enabled`, set `monitoring.prometheusPort` to the Prometheus pod port when it differs from the Service port, for example 9090 behind port 80. |
| `BULLSHIP_MONITOR_NAMESPACES` | `BULLSHIP_STEP_NAMESPACE` | Comma-separated namespaces the monitoring dashboard may show. A request for another namespace gets 403. The chart sets it from `monitoring.namespaces`, else `pipelines.namespaces`. |

The Go runtime memory limit is set to 80 % of the container memory limit, unless
`GOMEMLIMIT` is set.

## Use the SDKs

Go (evaluates in your process from the last config it received):

```go
import bullship "github.com/bullship-industries/bullship/sdk/go"

client, err := bullship.New(ctx, bullship.Options{
	URL: "http://bullship.flags.svc",
	Key: os.Getenv("BULLSHIP_API_KEY"), // a server key
	Env: "production",
	App: "checkout",
})
if err != nil {
	return err
}
defer client.Close()

if client.Bool("new-checkout", map[string]any{"country": "PL"}, false) {
	// ...
}
```

The Go SDK reports how often it evaluates each flag every minute
(`MetricsInterval`; a negative value turns it off). `App` names your application
on the Insights page.

While an A/B test runs on a flag, reading the flag also records which users saw
which variant. Send what they did afterwards with `Track`:

```go
client.Track("purchase", map[string]any{"userId": "42"}, 129.0)
```

Events go out every 10 seconds and on `Close`. `DisableExperiments` turns them off.

TypeScript (the evaluated flags for one user):

```ts
import { BullshipClient } from '@bullship/sdk'

const flags = new BullshipClient({ url, key: clientKey, env: 'production', context: { userId: '42' } })
await flags.ready({ timeoutMs: 3000 })
if (flags.isEnabled('new-checkout')) {
  // ...
}
```

On a server, `experiments: true` with a server key also records A/B test
exposures. `track` sends what the user did, and `close` returns a promise that
resolves when the last events are sent:

```ts
const flags = new BullshipClient({ url, key: serverKey, env: 'production', context: { userId: '42' }, experiments: true })
await flags.ready()
flags.getValue('checkout-button', 'blue')
flags.track('purchase', 129)
await flags.close()
```

A/B test results count only applications that use the Go SDK or this option.

The TypeScript, Python, Java, .NET, Rust, PHP and Ruby SDKs are in
[`sdk/js`](sdk/js), [`sdk/python`](sdk/python), [`sdk/java`](sdk/java),
[`sdk/dotnet`](sdk/dotnet), [`sdk/rust`](sdk/rust), [`sdk/php`](sdk/php) and
[`sdk/ruby`](sdk/ruby). These source packages are not yet published to language
registries. PHP's client is a blocking stream loop intended for a long-running
worker; the other added clients own a background reconnecting worker.

## How it works

One pod keeps all flags in memory and serves every read from there. A change is
written to SQLite on the volume first, then goes out to the SDKs over their
streams. There is one pod on purpose: SQLite has one writer, and two pods would
each keep their own copy.

So an outage of Bullship means that nobody can change flags. It does not mean
that flags evaluate wrongly: the SDKs keep the flags they have. The next
section says how to make sure of that.

## Run it safely

Bullship runs as one pod. An upgrade or a node drain stops it for a few seconds.
The SDKs make this safe:

- An SDK keeps the last flags it received and uses them while the server is down.
- It reconnects after a random wait. The first wait is below 1 s, and the limit
  doubles after each failed attempt, up to 30 s. A restart therefore does not
  bring all clients back at the same moment. (The TypeScript SDK also waits for
  a `Retry-After` it gets, up to the same limit.)
- It replaces a stream that sends nothing for 50 s (two server heartbeats), for
  example after a NAT or a proxy dropped the connection without a reset.

Follow two rules in your application.

### 1. Gate readiness on the first config

A pod that takes traffic before it has the flags uses the defaults in your code.
Make the readiness probe wait for the SDK.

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
flags.ready().then(() => (flagsLoaded = true), (e) => console.error(e)) // rejects on 401 or 403
app.get('/readyz', (_req, res) => res.sendStatus(flagsLoaded ? 200 : 503))
```

A pod that is already running keeps its flags while Bullship is down. Only new
pods wait. If Bullship is down during a rollout of your application, the rollout
waits too, and the old pods keep serving with their flags.

Where nothing can wait, such as a script or a browser page, use
`await flags.ready({ timeoutMs: 3000 })` and continue with the defaults after a
timeout. The client keeps trying after the timeout.

### 2. Make both defaults the safe state

A flag has two defaults:

| Default | Where you set it | When it applies |
|---|---|---|
| In code | `client.Bool(key, ctx, def)`, `getValue(key, fallback)`; `isEnabled` gives `false` | before the first config, and for a flag that does not exist |
| On the server | the flag's default value in the UI | when the flag is disabled, and when no rule matches |

Set both to the value that is safe when nobody has decided anything: the old code
path, the feature off. Then a new pod, a deleted flag and a disabled flag all fall
back to the same safe behaviour.

### Wrong key or environment

- A 401 or 403 does not go away on its own. The TypeScript SDK stops and
  `ready()` rejects. The Go SDK keeps trying and reports each failure to
  `Options.OnError`: log it.
- A 404 (the environment does not exist yet) and a 5xx are retried.
- A server that has no free stream answers 503 with `Retry-After`. The TypeScript
  SDK waits that long before it tries again. The Go SDK reads the config with
  plain requests until it gets a stream.

## More

- [Operations](docs/operations.md): back up, restore, upgrade, roll back, API keys from Secrets, Litestream.
- [Architecture](docs/arc42.md).
- [Security](SECURITY.md): how to run it safely, what the project checks, how to report a problem.
- [Contributing](CONTRIBUTING.md).

## License

[Apache-2.0](LICENSE).
