---
title: Configuration
description: Every environment variable and runtime setting of the Bullship server, with defaults and validation rules.
---

# Configuration

The Bullship server reads environment variables at start. It has no configuration file. A value the server cannot use stops it with a message that says why. The Helm chart sets most variables from [chart values](helm-chart.md); set the others with `extraEnv`.

## Core environment variables

| Variable | Default | Meaning and rules |
|---|---|---|
| `BULLSHIP_DB` | `bullship.db` in the working directory; `/data/bullship.db` in the image | Path of the SQLite database. |
| `BULLSHIP_ADDR` | `:8080` | Listen address (`host:port`) for the UI, the API and the probes. |
| `BULLSHIP_METRICS_ADDR` | empty (off) | Listen address for [metrics](../operations/observability.md#prometheus-metrics). This listener has no authentication. |
| `BULLSHIP_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `BULLSHIP_MAX_STREAMS` | `1000` | Open streams at one time, `0` or more. `0` means no cap. Above the cap the server answers 503 with `Retry-After`. |
| `BULLSHIP_CORS_ORIGINS` | none | Comma-separated origins that may call the stream, evaluate and [OFREP](../sdks/openfeature.md) routes from a browser. The match is exact. |
| `BULLSHIP_TRUSTED_PROXIES` | none | Comma-separated IP addresses or CIDRs. Only from these peers does the server read `X-Forwarded-For` for the client IP in audit and login events and in the sign-in limit. |
| `GOMEMLIMIT` | 80 % of the cgroup v2 memory limit | Go runtime soft memory limit. The server sets it only when the variable is not set and `/sys/fs/cgroup/memory.max` holds a number. On a cgroup v1 node, set it yourself. |

## Admin credentials

The server does not start without an admin credential: an admin token, or an active admin key in the database.

| Variable | Default | Meaning and rules |
|---|---|---|
| `BULLSHIP_ADMIN_TOKEN_FILE` | none | File with the admin token. The server trims white space. An empty file stops the start. |
| `BULLSHIP_ADMIN_TOKEN` | none | The admin token itself. It shows in the process environment, so prefer the file. Do not set both. |
| `BULLSHIP_ADMIN_EMAIL` | none | Email of the first admin user. Set it together with `BULLSHIP_ADMIN_PASSWORD`. |
| `BULLSHIP_ADMIN_PASSWORD` | none | Password of the first admin user, 8 to 72 bytes. |

An admin token has at least 16 characters. Generate one with `openssl rand -hex 32`. The server creates the first admin user from the email and password only while it has no users.

## OIDC login

Set all four `BULLSHIP_OIDC_*` connection variables, or none. See [access control](../guides/access-control.md).

| Variable | Default | Meaning |
|---|---|---|
| `BULLSHIP_OIDC_ISSUER` | none | Issuer URL. |
| `BULLSHIP_OIDC_CLIENT_ID` | none | Client ID. |
| `BULLSHIP_OIDC_CLIENT_SECRET` | none | Client secret. |
| `BULLSHIP_OIDC_REDIRECT_URL` | none | Absolute redirect URL. |
| `BULLSHIP_OIDC_GROUPS_CLAIM` | `groups` | ID token claim with the group names. |

## API keys from files

| Variable | Default | Meaning |
|---|---|---|
| `BULLSHIP_KEYS` | none | One [static API key](../operations/static-api-keys.md) per line. |

The line format is:

```text
<name> <server|client> <environment> <token file> [<project>,<project>...]
```

Blank lines and lines that start with `#` are skipped. Without projects, the key covers all projects.

## Pipelines and monitoring

| Variable | Default | Meaning and rules |
|---|---|---|
| `BULLSHIP_STEP_NAMESPACE` | `default` | Namespace of pipeline Jobs when a block has no `namespace`. |
| `BULLSHIP_STEP_SERVICE_ACCOUNT` | the namespace default | Service account of pipeline step pods. |
| `BULLSHIP_KUBE_API` | the in-cluster API server | Kubernetes API URL, for a server outside a cluster. Plain `http` is accepted only for `localhost`, `127.0.0.1` and `::1`. The server verifies TLS with the system root certificates. Needs `BULLSHIP_KUBE_TOKEN_FILE`. |
| `BULLSHIP_KUBE_TOKEN_FILE` | the in-cluster token | File with the bearer token for `BULLSHIP_KUBE_API`. |
| `BULLSHIP_PROMETHEUS_URL` | none | Prometheus base URL for the [Monitoring page](../guides/monitoring.md) and [query safeguards](../guides/release-templates.md#prometheus-query-safeguards). Without it, query safeguards are refused. `http` or `https`, with a host, without a query or fragment. |
| `BULLSHIP_MONITOR_NAMESPACES` | the value of `BULLSHIP_STEP_NAMESPACE` | Comma-separated namespaces the Monitoring page may show. |

In a cluster, the server detects the API server from `KUBERNETES_SERVICE_HOST` and `KUBERNETES_SERVICE_PORT`, which Kubernetes sets. When the server cannot build a Kubernetes client, it logs a warning and starts. [Pipeline](../guides/pipelines.md) container blocks then fail, and the Monitoring page shows no pods.

## Runtime settings

Three settings live in the database and change without a restart.

| Key | Default | Allowed values | Effect |
|---|---|---|---|
| `default_root_role` | `"viewer"` | name of an existing root role | Root role of a user created by OIDC login. |
| `audit_retention_days` | `365` | integer 0 to 36500 | Days to keep audit and login events. `0` keeps them forever. See [audit](../guides/audit.md). |
| `stale_after_days` | `30` | integer 1 to 400 | Days without a varying result before a flag counts as stale. See [insights](../guides/insights.md). |

## HTTP API

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /api/settings` | any admin key or signed-in user | Read the three settings. |
| `PUT /api/settings/{key}` | `user.manage` | Set one setting. |

The body of `PUT /api/settings/{key}` is the JSON value itself. The response repeats the value.

```bash
curl -X PUT "$BULLSHIP_URL/api/settings/audit_retention_days" \
  -H "Authorization: Bearer $TOKEN" \
  -d '90'
```

```json
90
```

The server answers 404 for an unknown key and 400 for a value outside the allowed range.
