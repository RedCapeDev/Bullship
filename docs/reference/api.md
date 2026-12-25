---
title: HTTP API
description: "Bullship HTTP API conventions, authentication, errors, limits, headers and the index of all routes."
---

# HTTP API

The API and the web UI share one listener (default `:8080`). The server speaks plain HTTP. In examples, `$BULLSHIP_URL` is the base URL and `$TOKEN` is the admin token or an admin key.

## Authentication header

Send a token as a Bearer token.

```bash
curl "$BULLSHIP_URL/api/flags" -H "Authorization: Bearer $TOKEN"
```

A signed-in user sends the `bullship_session` cookie. Stream routes also accept a client key as `?key=`, and [OFREP routes](../sdks/openfeature.md) also accept `X-API-Key`. [`/mcp`](../guides/mcp.md) accepts only a Bearer token. See [access control](../guides/access-control.md) for the order of checks, key types and token formats.

| Caller name on this page | Meaning |
|---|---|
| Management | A signed-in user, or an admin key (including the admin token and service account keys). Server and client keys get 403 |
| Admin | The `admin` root role, or an admin key without a service account |
| A permission name | A management caller that has the permission, see [roles](../guides/access-control.md) |
| Server key, client key | An API key of that type, bound to the environment in the path |
| None | No credential |

A route marked server or client key also accepts admin keys, unless the table says "server key only". A signed-in user gets 403 `forbidden: API key required` on these routes.

## Request format

- Request bodies are JSON. The server does not require a `Content-Type` header.
- The server reads the first JSON value and ignores unknown fields.
- An empty body counts as an empty object, unless the route says otherwise.

## Key and name format

Keys of flags, environments, projects, segments, roles, groups, signal endpoints, action sets and release templates match `^[a-z0-9._-]{1,64}$`. An invalid key returns 400.

| Name | Limit |
|---|---|
| API key `name` | 1 to 100 characters |
| Service account `name` | 1 to 64 characters |

## Status codes

| Status | Meaning |
|---|---|
| 200 | Success with a JSON body |
| 202 | Signal accepted |
| 204 | Success with no body (`/api/metrics`, `/api/experiment-events`, CORS preflight) |
| 304 | The [OFREP](../sdks/openfeature.md#ofrep-etag) answer did not change |
| 400 | Invalid input |
| 401 | Missing or invalid credential |
| 403 | The caller may not do this, or would [give rights that it does not have](../guides/access-control.md#giving-rights-to-others) |
| 404 | Unknown object or route, a method that the path does not have, or a private project that the caller cannot see |
| 405 | A method other than `POST` on `/mcp` |
| 409 | Conflicts with the current state |
| 412 | The `If-Match` version of a [flag state write](../guides/flags.md#replace-a-flag-state) or the revision of a [segment write](../guides/flags.md#manage-segments) is not the current one |
| 413 | A body over 1 MiB on `/mcp` |
| 429 | Too many [password sign-in attempts](../guides/access-control.md#password-sign-in-and-sessions). The response has `Retry-After` |
| 500 | Internal error. The details are in the server log |
| 502 | A monitoring backend is unavailable |
| 503 | Too many open streams. The response has `Retry-After: 5` |

Deletions return `{"ok":true}`. The pipeline and run routes return `{}`, and `DELETE` on a release plan returns the plan.

## Error format

An error is plain text, not JSON: a category, a colon and a detail. [OFREP routes](../sdks/openfeature.md#ofrep-errors) and [`/mcp`](../guides/mcp.md) answer with JSON instead. A refused credential on `/mcp` is still plain text.

```text
conflict: built-in role viewer
```

The categories are `invalid` (400), `unauthorized` (401), `forbidden` (403), `not found` (404), `conflict` (409), `precondition failed` (412) and `too many attempts` (429). A 500 body is `internal error`. A request that matches no route gets `404 page not found`. Stream and monitoring errors such as `too many open streams` have no category.

## Limits and timeouts

| Limit | Value |
|---|---|
| JSON request body | 1 MiB |
| Signal body | 64 KiB |
| [Code reference](../guides/code-references.md) upload | 8 MiB |
| Stream context (`Bullship-Context` or `context`) | 8 KiB of JSON |
| Request line and headers | 32 KiB |
| Time to send the headers | 5 seconds |
| Time to send a body | 30 seconds |
| Time to read a response | 30 seconds |
| Idle connection | 2 minutes |
| Open streams | `BULLSHIP_MAX_STREAMS`, default 1000 |

A body over its limit returns 400, or 413 on `/mcp`. Headers over the limit get 431. The server limits only the rate of [password sign-in attempts](../guides/access-control.md#password-sign-in-and-sessions).

## CORS

CORS headers apply only to `/api/environments/{env}/stream`, `/api/environments/{env}/evaluate`, `/api/environments/{env}/evaluate/{key}` and the [OFREP routes](../sdks/openfeature.md), and only for an origin that is listed exactly in `BULLSHIP_CORS_ORIGINS`.

| Response header | Value |
|---|---|
| `Access-Control-Allow-Origin` | The request origin |
| `Vary` | `Origin` |
| `Access-Control-Expose-Headers` | `Retry-After` |
| `Access-Control-Allow-Headers` (preflight) | `Authorization, Content-Type, Bullship-Context, X-Bullship-App, X-Bullship-Instance` |
| `Access-Control-Allow-Methods` (preflight) | `GET, POST, OPTIONS` |
| `Access-Control-Max-Age` (preflight) | `600` |

The OFREP routes also allow `If-None-Match` and `X-API-Key` and expose `ETag`.

A preflight from a listed origin returns 204.

## Cache headers

| Response | Header |
|---|---|
| JSON answers and errors | `Cache-Control: no-store` |
| Server-sent event streams | `Cache-Control: no-cache`, `X-Accel-Buffering: no` |
| Audit export, 204 responses, UI files | No `Cache-Control` header |

## Security headers

Every response except `/livez`, `/readyz` and the metrics listener has these headers. The server sends no `Strict-Transport-Security`; set it at the proxy that ends TLS.

| Header | Value |
|---|---|
| `Content-Security-Policy` | `default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'` |
| `X-Content-Type-Options` | `nosniff` |
| `X-Frame-Options` | `DENY` |
| `Referrer-Policy` | `no-referrer` |

## Route index

### Sign-in and identity

| Method and path | Who | Page |
|---|---|---|
| `POST /api/auth/setup` | Setup token | [Access control](../guides/access-control.md) |
| `POST /api/auth/login` | None | [Access control](../guides/access-control.md) |
| `POST /api/auth/logout` | None | [Access control](../guides/access-control.md) |
| `POST /api/auth/password` | A signed-in user | [Access control](../guides/access-control.md#change-your-own-password) |
| `GET /api/auth/me` | Any credential | [Access control](../guides/access-control.md) |
| `GET /api/auth/methods` | None | [Access control](../guides/access-control.md) |
| `GET /api/auth/oidc/start` | None | [Access control](../guides/access-control.md) |
| `GET /api/auth/oidc/callback` | None | [Access control](../guides/access-control.md) |

### Users, service accounts and API keys

| Method and path | Who | Page |
|---|---|---|
| `GET /api/users` | Management | [Access control](../guides/access-control.md) |
| `POST /api/users` | `user.manage` | [Access control](../guides/access-control.md) |
| `PUT /api/users/{id}` | `user.manage` | [Access control](../guides/access-control.md) |
| `DELETE /api/users/{id}` | `user.manage` | [Access control](../guides/access-control.md) |
| `GET /api/admin/login-history` | `user.manage` | [Access control](../guides/access-control.md) |
| `GET /api/service-accounts` | Management | [Access control](../guides/access-control.md) |
| `POST /api/service-accounts` | `user.manage` | [Access control](../guides/access-control.md) |
| `PUT /api/service-accounts/{id}` | `user.manage` | [Access control](../guides/access-control.md) |
| `DELETE /api/service-accounts/{id}` | `user.manage` | [Access control](../guides/access-control.md) |
| `POST /api/service-accounts/{id}/keys` | `user.manage` | [Access control](../guides/access-control.md) |
| `GET /api/api-keys` | `apikey.manage` | [Access control](../guides/access-control.md) |
| `POST /api/api-keys` | `apikey.manage` | [Access control](../guides/access-control.md) |
| `DELETE /api/api-keys/{id}` | `apikey.manage` | [Access control](../guides/access-control.md) |

### Roles, groups, project access and settings

| Method and path | Who | Page |
|---|---|---|
| `GET /api/roles` | Management | [Access control](../guides/access-control.md) |
| `PUT /api/roles/{key}` | `user.manage` | [Access control](../guides/access-control.md) |
| `DELETE /api/roles/{key}` | `user.manage` | [Access control](../guides/access-control.md) |
| `GET /api/groups` | Management | [Access control](../guides/access-control.md) |
| `PUT /api/groups/{key}` | `user.manage` | [Access control](../guides/access-control.md) |
| `DELETE /api/groups/{key}` | `user.manage` | [Access control](../guides/access-control.md) |
| `GET /api/projects/{project}/access` | Management, project visible | [Access control](../guides/access-control.md) |
| `PUT /api/projects/{project}/access` | `project.manage` | [Access control](../guides/access-control.md) |
| `GET /api/settings` | Management | [Access control](../guides/access-control.md) |
| `PUT /api/settings/{key}` | `user.manage` | [Access control](../guides/access-control.md) |

### Flags, environments, projects and segments

| Method and path | Who | Page |
|---|---|---|
| `GET /api/flags` | Management, visible projects only | [Flags](../guides/flags.md) |
| `PUT /api/flags/{key}` | `flag.create` or `flag.update` | [Flags](../guides/flags.md) |
| `DELETE /api/flags/{key}` | `flag.delete` | [Flags](../guides/flags.md) |
| `GET /api/environments` | Management | [Flags](../guides/flags.md) |
| `PUT /api/environments/{env}` | `env.manage` | [Flags](../guides/flags.md) |
| `DELETE /api/environments/{env}` | `env.manage` | [Flags](../guides/flags.md) |
| `PUT /api/environments/{env}/flags/{key}` | `state.write` | [Flags](../guides/flags.md) |
| `GET /api/environments/{env}/flags/{key}/history` | Management, project visible | [Flags](../guides/flags.md#list-earlier-versions-of-a-flag-state) |
| `GET /api/projects` | Management, visible projects only | [Flags](../guides/flags.md) |
| `PUT /api/projects/{project}` | `project.manage` | [Flags](../guides/flags.md) |
| `DELETE /api/projects/{project}` | `project.manage` | [Flags](../guides/flags.md) |
| `GET /api/segments` | Management, global and visible segments | [Flags](../guides/flags.md) |
| `PUT /api/segments/{key}` | `segment.manage` | [Flags](../guides/flags.md) |
| `DELETE /api/segments/{key}` | `segment.manage` | [Flags](../guides/flags.md) |
| `GET /api/segments/{key}/usage` | Management; project segments need a visible project | [Flags](../guides/flags.md) |

### Evaluation, streams and SDK reporting

| Method and path | Who | Page |
|---|---|---|
| `POST /api/environments/{env}/evaluate` | Server or client key | [Protocol](../sdks/protocol.md) |
| `POST /api/environments/{env}/evaluate/{key}` | Server or client key | [Protocol](../sdks/protocol.md) |
| `GET /api/environments/{env}/stream` | Server or client key | [Protocol](../sdks/protocol.md) |
| `GET /api/environments/{env}/config` | Server key | [Protocol](../sdks/protocol.md) |
| `GET /api/environments/{env}/config/stream` | Server key | [Protocol](../sdks/protocol.md) |
| `POST /api/environments/{env}/explain/{key}` | Management, project visible | [Evaluation](evaluation.md#explain-a-value) |
| `POST /ofrep/v1/evaluate/flags` | Server key or client key only | [OpenFeature](../sdks/openfeature.md) |
| `POST /ofrep/v1/evaluate/flags/{key}` | Server key or client key only | [OpenFeature](../sdks/openfeature.md) |
| `POST /api/metrics` | Server key only | [Insights](../guides/insights.md) |
| `POST /api/experiment-events` | Server key only | [Experiments](../guides/experiments.md) |

### Change requests

| Method and path | Who | Page |
|---|---|---|
| `GET /api/projects/{project}/environments/{env}/change-requests` | Management, project visible | [Change requests](../guides/change-requests.md) |
| `PUT /api/projects/{project}/environments/{env}/change-requests` | `project.manage` | [Change requests](../guides/change-requests.md) |
| `GET /api/change-requests` | Management, visible projects only | [Change requests](../guides/change-requests.md) |
| `POST /api/change-requests` | `state.write` | [Change requests](../guides/change-requests.md) |
| `GET /api/change-requests/{id}` | Management, project visible | [Change requests](../guides/change-requests.md) |
| `PUT /api/change-requests/{id}` | The author | [Change requests](../guides/change-requests.md) |
| `POST /api/change-requests/{id}/{action}` | Depends on the action | [Change requests](../guides/change-requests.md) |

The actions are `submit` (author), `approve` (a user with `changerequest.approve` who is not the author), `reject` (`changerequest.approve`), `cancel` (author or `changerequest.approve`, see [who can do what](../guides/change-requests.md#who-can-do-what)), `apply` and `schedule` (`state.write`).

### Release templates and release plans

| Method and path | Who | Page |
|---|---|---|
| `GET /api/release-templates` | Management | [Release templates](../guides/release-templates.md) |
| `PUT /api/release-templates/{key}` | Admin | [Release templates](../guides/release-templates.md) |
| `DELETE /api/release-templates/{key}` | Admin | [Release templates](../guides/release-templates.md) |
| `GET /api/environments/{env}/flags/{key}/release` | Management, project visible | [Release templates](../guides/release-templates.md) |
| `POST /api/environments/{env}/flags/{key}/release` | `state.write` | [Release templates](../guides/release-templates.md) |
| `DELETE /api/environments/{env}/flags/{key}/release` | `state.write` | [Release templates](../guides/release-templates.md) |
| `POST /api/environments/{env}/flags/{key}/release/{action}` | `state.write` | [Release templates](../guides/release-templates.md) |

The actions are `advance`, `pause`, `resume` and `rollback`.

### Experiments

| Method and path | Who | Page |
|---|---|---|
| `GET /api/experiments` | Management, visible projects only | [Experiments](../guides/experiments.md) |
| `GET /api/experiments/{key}` | Management, project visible | [Experiments](../guides/experiments.md) |
| `GET /api/experiments/{key}/results` | Management, project visible | [Experiments](../guides/experiments.md) |
| `PUT /api/experiments/{key}` | `state.write` | [Experiments](../guides/experiments.md) |
| `DELETE /api/experiments/{key}` | `state.write` | [Experiments](../guides/experiments.md) |
| `POST /api/experiments/{key}/start` | `state.write` | [Experiments](../guides/experiments.md) |
| `POST /api/experiments/{key}/stop` | `state.write` | [Experiments](../guides/experiments.md) |
| `POST /api/experiments/{key}/ship` | `state.write` | [Experiments](../guides/experiments.md) |

### Insights

| Method and path | Who | Page |
|---|---|---|
| `GET /api/insights/flags/{key}` | Management, flag visible | [Insights](../guides/insights.md) |
| `GET /api/insights/sparklines` | Management, visible flags only | [Insights](../guides/insights.md) |
| `GET /api/insights/clients` | Management | [Insights](../guides/insights.md) |
| `GET /api/insights/stale` | Management, visible flags only | [Insights](../guides/insights.md) |

### Signals and action sets

| Method and path | Who | Page |
|---|---|---|
| `POST /api/signals/{endpoint}` | Signal endpoint token | [Signals](../guides/signals.md) |
| `GET /api/signal-endpoints` | Admin | [Signals](../guides/signals.md) |
| `PUT /api/signal-endpoints/{key}` | Admin | [Signals](../guides/signals.md) |
| `POST /api/signal-endpoints/{key}/rotate` | Admin | [Signals](../guides/signals.md#rotate-the-token) |
| `DELETE /api/signal-endpoints/{key}` | Admin | [Signals](../guides/signals.md) |
| `GET /api/signal-endpoints/{key}/signals` | Admin | [Signals](../guides/signals.md) |
| `GET /api/action-sets` | Admin | [Signals](../guides/signals.md) |
| `PUT /api/action-sets/{key}` | Admin | [Signals](../guides/signals.md) |
| `POST /api/action-sets/{key}/check` | Admin | [Signals](../guides/signals.md#check-an-action-set) |
| `DELETE /api/action-sets/{key}` | Admin | [Signals](../guides/signals.md) |
| `GET /api/action-sets/{key}/runs` | Admin | [Signals](../guides/signals.md) |

### Audit

| Method and path | Who | Page |
|---|---|---|
| `GET /api/events` | `audit.read` | [Audit](../guides/audit.md) |
| `GET /api/events/export` | `audit.read` | [Audit](../guides/audit.md) |

### Webhooks

| Method and path | Who | Page |
|---|---|---|
| `GET /api/webhooks` | Admin | [Webhooks](../guides/webhooks.md) |
| `GET /api/webhook-events` | Admin | [Webhooks](../guides/webhooks.md) |
| `PUT /api/webhooks/{key}` | Admin | [Webhooks](../guides/webhooks.md) |
| `POST /api/webhooks/{key}/rotate` | Admin | [Webhooks](../guides/webhooks.md) |
| `DELETE /api/webhooks/{key}` | Admin | [Webhooks](../guides/webhooks.md) |
| `POST /api/webhooks/{key}/test` | Admin | [Webhooks](../guides/webhooks.md) |

### Code references

| Method and path | Who | Page |
|---|---|---|
| `GET /api/code-references` | Management, visible flags only | [Code references](../guides/code-references.md) |
| `GET /api/flags/{key}/code-references` | Management, project visible | [Code references](../guides/code-references.md) |
| `PUT /api/code-references/{repo}` | `flag.update` | [Code references](../guides/code-references.md) |
| `DELETE /api/code-references/{repo}` | `flag.update` | [Code references](../guides/code-references.md) |

### MCP

| Method and path | Who | Page |
|---|---|---|
| `POST /mcp` | Admin key or service account key | [MCP server](../guides/mcp.md) |

### Pipelines, runs and pipeline releases

| Method and path | Who | Page |
|---|---|---|
| `GET /api/pipelines` | Admin | [Pipelines](../guides/pipelines.md) |
| `POST /api/pipelines` | Admin | [Pipelines](../guides/pipelines.md) |
| `GET /api/pipelines/export` | Admin | [Pipelines](../guides/pipelines.md) |
| `GET /api/pipelines/{id}` | Admin | [Pipelines](../guides/pipelines.md) |
| `PUT /api/pipelines/{id}` | Admin | [Pipelines](../guides/pipelines.md) |
| `DELETE /api/pipelines/{id}` | Admin | [Pipelines](../guides/pipelines.md) |
| `GET /api/pipelines/{id}/versions/{v}` | Admin | [Pipelines](../guides/pipelines.md) |
| `POST /api/pipelines/{id}/plan` | Admin | [Pipelines](../guides/pipelines.md) |
| `POST /api/pipelines/{id}/runs` | Admin | [Pipelines](../guides/pipelines.md) |
| `GET /api/runs` | Admin | [Pipelines](../guides/pipelines.md) |
| `GET /api/runs/{id}` | Admin | [Pipelines](../guides/pipelines.md) |
| `GET /api/runs/{id}/stream` | Admin | [Pipelines](../guides/pipelines.md) |
| `POST /api/runs/{id}/cancel` | Admin | [Pipelines](../guides/pipelines.md) |
| `POST /api/runs/{id}/steps/{node}/approve` | Admin | [Pipelines](../guides/pipelines.md) |
| `GET /api/runs/{id}/steps/{node}/log` | Admin | [Pipelines](../guides/pipelines.md) |
| `GET /api/releases` | Admin | [Pipelines](../guides/pipelines.md) |

### Monitoring

| Method and path | Who | Page |
|---|---|---|
| `GET /api/monitor/status` | Admin | [Monitoring](../guides/monitoring.md) |
| `GET /api/monitor/pods` | Admin | [Monitoring](../guides/monitoring.md) |
| `GET /api/monitor/series` | Admin | [Monitoring](../guides/monitoring.md) |
| `GET /api/monitor/summary` | Admin | [Monitoring](../guides/monitoring.md) |

### Probes, metrics and UI

| Method and path | Who | Page |
|---|---|---|
| `GET /livez` | None | [Observability](../operations/observability.md) |
| `GET /readyz` | None | [Observability](../operations/observability.md) |
| `GET /metrics` on `BULLSHIP_METRICS_ADDR` | None | [Observability](../operations/observability.md) |
| `GET /` | None | The web UI files |
