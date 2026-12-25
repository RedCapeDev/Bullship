---
title: Audit log
description: "Audit event fields, the full list of event types, filters, NDJSON export and retention in Bullship."
---

# Audit log

Bullship records configuration changes as audit events in the SQLite database. A change and its event are written in one transaction. The event of an approval step is written before the run continues. Events never contain tokens, password hashes, key hashes, or webhook URLs and signing secrets. [Webhooks](webhooks.md) can send events to other systems.

## Audit event fields

```json
{"id":19,"at":"2026-12-24T19:27:38.216Z","actor_type":"action","actor_id":"disable-checkout","actor_name":"Disable checkout","before":null,"ip":"127.0.0.1","user_agent":"curl/8.5.0","type":"action.run","project":"","env":"","flag":"","target":"disable-checkout","data":{"results":[{"action":{"type":"disable_flag","project":"default","env":"production","flag":"new-checkout"},"changed":true}],"set":"disable-checkout","signal":1,"status":"ok"}}
```

| Field | Meaning |
|---|---|
| `id` | Increasing number. Use it as the cursor |
| `at` | Time in UTC |
| `type` | Event type, listed below |
| `actor_type` | `system`, `user`, `api_key`, `service_account`, `action` (a signal action set) or `safeguard` (a release safeguard) |
| `actor_id` | User id, key id (`env-token` for the admin token), service account id, action set key, signal endpoint key, `prometheus` for a query safeguard, or `system`. Can be empty for pipeline events |
| `actor_name` | Name of the actor |
| `project`, `env`, `flag` | Set when the event concerns one |
| `target` | Key or name of the changed object. Defaults to `project/env/flag` |
| `before` | State before the change for updates, deletions and revocations. `null` otherwise |
| `data` | State after the change, or details. `null` for deletions |
| `ip`, `user_agent` | Request origin. Empty for scheduled work. `user_agent` is cut at 256 bytes |

`ip` is the peer address. Bullship reads `X-Forwarded-For` only from proxies listed in `BULLSHIP_TRUSTED_PROXIES`. See [configuration](../reference/configuration.md).

## Event types

| Object | Event types |
|---|---|
| Flag | `flag.created`, `flag.updated`, `flag.deleted`, `state.updated` |
| Environment | `env.created`, `env.updated`, `env.deleted` |
| Project | `project.created`, `project.updated`, `project.deleted`, `access.updated` |
| Segment | `segment.created`, `segment.updated`, `segment.deleted` |
| Setting | `setting.updated` |
| API key | `apikey.created`, `apikey.revoked` |
| User | `user.created`, `user.updated`, `user.deleted` |
| Service account | `service_account.created`, `service_account.updated`, `service_account.deleted` |
| Role | `role.created`, `role.updated`, `role.deleted` |
| Group | `group.created`, `group.updated`, `group.deleted` |
| Change request | `cr.settings`, `cr.created`, `cr.updated`, `cr.submitted`, `cr.approved`, `cr.rejected`, `cr.cancelled`, `cr.scheduled`, `cr.applied`, `cr.conflict`, `cr.failed` |
| Signal endpoint and action set | `signal_endpoint.put`, `signal_endpoint.rotated`, `signal_endpoint.deleted`, `action_set.put`, `action_set.deleted`, `action.run` |
| Release template | `release_template.put`, `release_template.deleted` |
| Release plan | `release.started`, `release.advanced`, `release.paused`, `release.resumed`, `release.completed`, `release.rolled_back` |
| Experiment | `experiment.created`, `experiment.updated`, `experiment.started`, `experiment.stopped`, `experiment.shipped`, `experiment.deleted` |
| Code references | `code_references.put`, `code_references.deleted` |
| Webhook | `webhook.created`, `webhook.updated`, `webhook.rotated`, `webhook.deleted`, `webhook.disabled` |
| Pipeline | `pipeline.created`, `pipeline.saved`, `pipeline.deleted`, `run.started`, `run.cancelled`, `run.finished`, `step.approved`, `step.rejected`, `flag.set_by_pipeline`, `release.promoted` |

- Change request events (`cr.*`) have `project` and `env` but no `flag`. A `flag` filter does not find them.
- Pipeline events have no `project`, `env`, `flag`, `ip` or `before`. Their `target` is a pipeline id, run id or flag key. See [pipelines](pipelines.md).
- Deleting an environment or a service account records `apikey.revoked` for each active key it revokes, with the same actor.
- Sign-ins are not audit events. See the sign-in history in [access control](access-control.md).

## Filter the audit log

`GET /api/events` returns a JSON array, newest first. It needs `audit.read`. A caller with `audit.read` sees events of all projects, including private ones.

```bash
curl "$BULLSHIP_URL/api/events?project=default&env=production&type=state.updated&limit=20" \
  -H "Authorization: Bearer $TOKEN"
```

| Query parameter | Match |
|---|---|
| `type`, `target`, `project`, `env`, `flag` | Exact value |
| `actor` | Exact `actor_id` or `actor_name` |
| `from` | RFC 3339 time, inclusive |
| `to` | RFC 3339 time, exclusive |
| `limit` | Default 50. Values above 500 become 500. 0 returns 400 |
| `cursor` | Return events with an `id` below this value. `before` is an alias |

For the next page, set `cursor` to the `id` of the last event you received. An invalid number or time, or `from` after `to`, returns 400.

![Audit page with filters and the newest events](../assets/screenshots/audit.png)

## Export as NDJSON

`GET /api/events/export` returns all matching events, one JSON object per line, oldest first. It needs `audit.read` and takes the same filters. `limit` and `cursor` do not restrict the export.

```bash
curl "$BULLSHIP_URL/api/events/export?from=2026-12-01T00:00:00Z" \
  -H "Authorization: Bearer $TOKEN" -o bullship-audit.ndjson
```

The response has `Content-Type: application/x-ndjson`. The server streams it in batches. If a read fails after the first batch, the response ends early with status 200.

## Retention

The `audit_retention_days` setting controls how long Bullship keeps audit events and sign-in history.

| Value | Effect |
|---|---|
| `365` (default) | Delete older entries |
| `0` | Keep all entries |
| 1 to 36500 | Delete entries older than this many days |

The purge runs when the server starts and then every 24 hours. Deleted entries cannot be recovered. Export the events that you must keep.

```bash
curl -X PUT "$BULLSHIP_URL/api/settings/audit_retention_days" \
  -H "Authorization: Bearer $TOKEN" -d '90'
```

The change needs `user.manage`. A value outside the range returns 400.

## Audit lines in the server log

Separate from the audit log, the server writes a log line with `"msg":"audit"` for each successful change through a route that only management callers can use. It has the id and name of the key, the method, route, path and status. For a signed-in user the key fields hold the user id and name. See [observability](../operations/observability.md).

## HTTP API

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /api/events` | `audit.read` | List events with filters |
| `GET /api/events/export` | `audit.read` | Export events as NDJSON |
