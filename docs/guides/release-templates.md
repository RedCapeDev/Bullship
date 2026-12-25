---
title: Release templates and release plans
description: How to roll out a flag in milestones with timers, safeguards, approvals and rollback, and what each release state allows.
---
# Release templates and release plans

A release template is a named, ordered list of milestones. A release plan is one run of a template on one flag in one environment. Each milestone is a set of rules that the release writes to the flag state.

## Release templates

| Field | Type | Required | Limits |
|---|---|---|---|
| `key` | string | From the URL | `^[a-z0-9._-]{1,64}$` |
| `name` | string | Yes | Not blank |
| `description` | string | No | |
| `milestones` | array | Yes | 1 to 50 |

Each milestone:

| Field | Type | Required | Notes |
|---|---|---|---|
| `name` | string | Yes | Not blank |
| `rules` | array | Yes | At least one. Same [rule fields](../reference/evaluation.md#rule-fields) as a flag state |
| `advance_after` | string | No | Positive duration such as `30m` or `24h` (units `ns`, `us`, `ms`, `s`, `m`, `h`). Empty means the milestone waits for a manual advance |

A template is not tied to a flag or environment. A plan copies the milestones when it starts, so a later template edit or delete does not change a running plan.

## Start a release

Starting a release records the current flag state and writes milestone 1. The written state has `enabled: true`, the `default` from before the release, and the rules of the milestone. The rules that the flag had before the release are not merged in.

Start returns:

| Status | When |
|---|---|
| 400 | A safeguard is invalid or names an unknown signal endpoint, or a milestone uses a segment the flag cannot use |
| 403 | A caller who is not an admin sends a [query safeguard](#prometheus-query-safeguards) |
| 404 | Unknown flag, environment or template |
| 409 | The flag already has an unfinished release in the environment, or a [running experiment](experiments.md) |

A release is unfinished in the states `active`, `paused` and `awaiting_approval`.

## Release plan states

| State | advance or timer | pause | resume | rollback | stop | safeguard | request applied | request ended otherwise |
|---|---|---|---|---|---|---|---|---|
| `active` | next milestone, or `completed` after the last | `paused` | 409 | `rolled_back` | `rolled_back`, no write | `paused` or `rolled_back` | | |
| `paused` | 409 (timer ignored) | 409 | `active` | `rolled_back` | `rolled_back`, no write | only a rollback safeguard acts | | |
| `awaiting_approval` | 409 (timer ignored) | 409 | 409 | 409 | 409 | remembered | `active`, or `paused` after a safeguard or an edit of the request | first milestone: `rolled_back`; later: `paused` at the previous one |
| `completed`, `rolled_back` | 409 (timer ignored) | 409 | 409 | 409 | 409 | ignored | | |

`completed` and `rolled_back` are final. To release again, start a new plan. Resume restarts the full `advance_after` of the current milestone.

## Releases in a protected environment

In an environment that [requires approval](change-requests.md), each milestone becomes a change request in the state `in_review`, also for a timed step. The plan waits in `awaiting_approval` and `pending_cr` holds the request id.

The author of the request is the person who advanced. For a timed step it is the person who started the release. That person cannot approve it. The request title is `Release FLAG: MILESTONE`. Apply or schedule it like any other change request.

A request "ends otherwise" when it is rejected, cancelled, `conflict` or `failed`. If someone edits the request so that it no longer matches the milestone and then applies it, the plan pauses one milestone back. The edited state stays live and resume returns 409.

## Changes made outside a release

A release does not overwrite a change made outside it. Before each write it compares the flag state version with the one it last wrote. Before it moves forward it also compares the segments that the milestones and the earlier state use.

On a difference, a manual action returns 409. A timer or safeguard pauses the plan and puts the cause in `reason`. To keep the outside change, stop the release.

A segment edit still changes the live milestone at once, as for any rule.

Deleting the flag, moving it to another project or deleting the environment ends the plan as `rolled_back` without writing flag state. It also cancels the timer and the pending change request.

## Roll back and stop

A rollback writes the previous milestone, or at milestone 1 the flag state from before the release. The plan ends as `rolled_back`. A rollback does not need approval in a protected environment. It returns 409 when the flag state changed outside the release, or when a protected environment has a changed segment in the state to restore.

A stop ends the plan as `rolled_back` and leaves the flag state as it is.

## Safeguards

A safeguard pauses the release or rolls it back. It watches either a [signal endpoint](signals.md) or a [Prometheus query](#prometheus-query-safeguards). You give the safeguards when you start the release. A release has at most 20.

| Field | Type | Required | Default |
|---|---|---|---|
| `endpoint` | string | One of `endpoint` and `query` | |
| `filters` | array of [conditions](../reference/evaluation.md#condition-operators) | No, signal safeguards only | `[]`, which matches every signal |
| `query` | string | One of `endpoint` and `query` | At most 2000 bytes |
| `op` | `<` or `>` | With `query` | |
| `value` | number | With `query` | |
| `rollback` | boolean | No | `false` (pause) |

A signal safeguard trips when a signal arrives on the endpoint and passes the filters. A signal endpoint that an unfinished plan uses cannot be deleted.

A rollback that is refused pauses the plan and records why. A safeguard that trips while a change request is pending is only remembered. The request can still be applied, and the plan then pauses without a rollback.

## Prometheus query safeguards

A query safeguard compares a PromQL result with a threshold. It needs [`BULLSHIP_PROMETHEUS_URL`](../reference/configuration.md#pipelines-and-monitoring). Without it, the start returns 400.

Only a caller with the `admin` root role, or an admin key without a service account, can add a query safeguard. A query can read everything in the configured Prometheus. Everyone who can see the flag sees the query and its last value.

- The server runs the query every 30 seconds. The safeguard trips when the comparison is true. The comparison is strict.
- The query must return a number or exactly one series. No data, more series, a value that is not finite or an error never trips the safeguard.
- A query has 5 seconds. Equal queries run once, at most 8 run at a time, and one round takes at most 20 seconds.
- A paused plan checks only the queries of safeguards with `rollback: true`.
- The `reason` of the plan names the query, cut to 200 characters, and the value.
- The audit event has the actor type `safeguard` and the actor id `prometheus`.
- The server sends no credentials to Prometheus and follows no redirect.

The `GET` of a release adds `checks`, one entry for each query safeguard that ran: `safeguard` (position in the list), `at`, and `value` or `error`. The server keeps them in memory, so they are empty after a restart.

```sh
curl -X POST "$BULLSHIP_URL/api/environments/production/flags/new-checkout/release" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"template":"gradual","safeguards":[{"query":"sum(rate(http_requests_total{code=~\"5..\"}[5m]))","op":">","value":5,"rollback":true}]}'
```

## Timers and history

A timed step survives a server restart. Timed steps continue when the person who started the release loses the permission or is disabled.

The server keeps the newest 20 plans per flag and environment. The API returns only the latest one. The [audit log](audit.md) records `release_template.put`, `release_template.deleted`, `release.started`, `release.advanced`, `release.paused`, `release.resumed`, `release.completed` and `release.rolled_back`.

## Releases in the web UI

The Release templates page creates templates with percentage milestones that serve `true`, and deletes templates. Other rules and template edits need the API.

The Release panel on a flag's detail view starts a release and controls it. You add signal safeguards and query safeguards there, and it shows the last check of each query. Safeguard filters need the API.

![Release panel of the flag fast-search at the first of three milestones, with a signal safeguard](../assets/screenshots/release-plan.png)

## HTTP API

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /api/release-templates` | Signed in user or admin key | List templates |
| `PUT /api/release-templates/{key}` | `admin` root role or admin key | Create or replace a template |
| `DELETE /api/release-templates/{key}` | `admin` root role or admin key | Delete a template |
| `GET /api/environments/{env}/flags/{key}/release` | See the project | Read the latest plan with its milestones |
| `POST /api/environments/{env}/flags/{key}/release` | `state.write` | Start a release |
| `POST /api/environments/{env}/flags/{key}/release/{action}` | `state.write` | `advance`, `pause`, `resume` or `rollback` |
| `DELETE /api/environments/{env}/flags/{key}/release` | `state.write` | Stop the release |

The `GET` returns 404 when the flag has no plan in the environment. An action returns 404 when there is no plan, and 409 when the state does not allow it. An unknown action name, including `stop` as a `POST`, returns 404.

### Save a template

```sh
curl -X PUT "$BULLSHIP_URL/api/release-templates/gradual" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"Gradual rollout","description":"1, 10, 100 percent","milestones":[{"name":"1%","rules":[{"conditions":[],"rollout":{"percent":1},"value":true}],"advance_after":"1h"},{"name":"10%","rules":[{"conditions":[],"rollout":{"percent":10},"value":true}],"advance_after":"24h"},{"name":"100%","rules":[{"conditions":[],"value":true}],"advance_after":""}]}'
```

The response is the saved template with its `key`. Returns 400 for an invalid key, name, milestone, rule or duration. `DELETE` returns `{"ok":true}`, or 404 for an unknown template.

### Start a release with a safeguard

The body fields are `template` (string, required) and `safeguards` (array, optional). The signal endpoint `alerts` must exist.

```sh
curl -X POST "$BULLSHIP_URL/api/environments/production/flags/new-checkout/release" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"template":"gradual","safeguards":[{"endpoint":"alerts","rollback":true}]}'
```

```json
{
  "id": 1,
  "template": "gradual",
  "project": "shop",
  "flag": "new-checkout",
  "env": "production",
  "current": 0,
  "state": "active",
  "reason": "",
  "safeguards": [{"endpoint": "alerts", "filters": [], "rollback": true}],
  "started_at": "2026-12-24T19:27:42.110691748Z",
  "milestone_started_at": "2026-12-24T19:27:42.112062733Z",
  "pending_cr": null
}
```

`current` is the zero-based milestone position. The `GET` adds a `milestones` array.

### Control a release

```sh
curl -X POST "$BULLSHIP_URL/api/environments/production/flags/new-checkout/release/advance" \
  -H "Authorization: Bearer $TOKEN"
```

```sh
curl -X DELETE "$BULLSHIP_URL/api/environments/production/flags/new-checkout/release" \
  -H "Authorization: Bearer $TOKEN"
```

Both return the plan.
