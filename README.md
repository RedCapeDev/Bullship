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

[Website](https://bullship.cc) ·
[Install](#install-on-kubernetes) ·
[Docker](#run-with-docker) ·
[SDKs](#use-the-sdks) ·
[How it works](#how-it-works) ·
[Documentation](docs/index.md)

</div>

<p align="center">
  <img src="docs/assets/screenshots/rollout.gif" alt="Opening the flag new-checkout, raising its rollout from 25 to 50 percent, checking the difference and saving it in production" width="100%">
</p>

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

## A look inside

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="docs/assets/screenshots/experiment.png"><img src="docs/assets/screenshots/experiment.png" alt="Experiment page with two variants of a pay button and the result Better"></a>
      <br><b>Experiments</b><br>Compare variants on your own metrics and see the interval, not only the winner. <a href="docs/guides/experiments.md">Guide</a>
    </td>
    <td width="50%" valign="top">
      <a href="docs/assets/screenshots/pipeline.png"><img src="docs/assets/screenshots/pipeline.png" alt="Finished pipeline run on a canvas, with the log of the test step"></a>
      <br><b>Pipelines</b><br>Test, deploy, ask for approval, turn on a flag and check a metric in one run. <a href="docs/guides/pipelines.md">Guide</a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="docs/assets/screenshots/change-request.png"><img src="docs/assets/screenshots/change-request.png" alt="Change request in review with the old and new value of each changed field"></a>
      <br><b>Change requests</b><br>Protect an environment and review each change before it goes live. <a href="docs/guides/change-requests.md">Guide</a>
    </td>
    <td width="50%" valign="top">
      <a href="docs/assets/screenshots/dashboard.png"><img src="docs/assets/screenshots/dashboard.png" alt="Dashboard with run status, the latest release and CPU and memory charts"></a>
      <br><b>Monitoring</b><br>See runs, releases and the CPU and memory of your pods in one place. <a href="docs/guides/monitoring.md">Guide</a>
    </td>
  </tr>
</table>

The screenshots show sample data.

## Install on Kubernetes

```bash
kubectl create secret generic bullship-admin --from-literal=admin-token=$(openssl rand -hex 32)
```

```bash
helm install bullship oci://ghcr.io/redcapedev/charts/bullship --version 0.4.0 --set auth.existingSecret=bullship-admin
```

The output tells you how to open the UI and get the admin token. The
[getting started guide](docs/getting-started.md) goes on to a first flag and an
API key. All values are in the [Helm chart reference](docs/reference/helm-chart.md).

## Run with Docker

```bash
openssl rand -hex 32 > admin-token
```

```bash
docker run --rm -p 127.0.0.1:8080:8080 -v bullship-data:/data \
  -v "$PWD/admin-token:/run/secrets/admin-token:ro" \
  -e BULLSHIP_ADMIN_TOKEN_FILE=/run/secrets/admin-token \
  ghcr.io/redcapedev/bullship:0.4.0
```

Open http://localhost:8080 and sign in with the token in `admin-token`.

The server reads environment variables only. They are listed in
[Configuration](docs/reference/configuration.md).

## Use the SDKs

Go (evaluates in your process from the last config it received):

```go
import bullship "github.com/redcapedev/bullship/sdk/go"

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

TypeScript (the evaluated flags for one user):

```ts
import { BullshipClient } from '@bullship/sdk'

const flags = new BullshipClient({ url, key: clientKey, env: 'production', context: { userId: '42' } })
await flags.ready({ timeoutMs: 3000 })
if (flags.isEnabled('new-checkout')) {
  // ...
}
```

The [SDK documentation](docs/sdks/index.md) covers all eight SDKs, how to gate
readiness on the first config and how to choose safe defaults.

## How it works

One pod keeps all flags in memory and serves every read from there. A change is
written to SQLite on the volume first, then goes out to the SDKs over their
streams. There is one pod on purpose: SQLite has one writer, and two pods would
each keep their own copy.

So an outage of Bullship means that nobody can change flags. It does not mean
that flags evaluate wrongly: the SDKs keep the flags they have.

## Documentation

| | |
|---|---|
| [Documentation index](docs/index.md) | Guides, reference, operations and architecture. |
| [Backup and restore](docs/operations/backup-restore.md), [upgrade](docs/operations/upgrade.md) | Keep the data safe. |
| [HTTP API](docs/reference/api.md) | All routes, authentication and errors. |
| [llms.txt](docs/llms.txt) | The page list for language models. |
| [Security](SECURITY.md) | How to report a problem and verify a release. |
| [Contributing](CONTRIBUTING.md) | How to build, test and send a change. |

## License

[Apache-2.0](LICENSE).
