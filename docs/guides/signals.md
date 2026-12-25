---
title: Signals and action sets
description: "How an alert or webhook enables or disables a flag in Bullship: signal endpoints, filters, actions, cooldown and runs."
---

# Signals and action sets

A signal endpoint is a named inbound URL with its own token. A system such as Alertmanager posts a JSON object to it. An action set watches one endpoint and, when its filters match, enables or disables flags. A release safeguard can also watch an endpoint, see [release templates](release-templates.md).

Action sets do not wait for [change requests](change-requests.md). Their writes apply at once, also in protected environments.

All management routes on this page need the `admin` root role or an admin key without a service account. A service account needs the `admin` root role.

## Set up a kill switch

1. Create a [service account](access-control.md) that has `state.write` on the project and environment.
2. Create a signal endpoint and keep its token.
3. Create an action set that uses the endpoint and the service account.
4. Point the sender at `POST /api/signals/{endpoint}`.

### Create a signal endpoint

```bash
curl -X PUT "$BULLSHIP_URL/api/signal-endpoints/alertmanager" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"Alertmanager"}'
```

```json
{"key":"alertmanager","name":"Alertmanager","created_at":"2026-12-24T19:27:38.134Z","token":"bs_sig_8967bd92590ca8aa048334c8d622aaadfa103169a26f4b1e3d8deb75e378298a"}
```

The token appears only in the response that creates the endpoint. A second `PUT` changes the name and returns no token. Bullship stores a hash of the token. To replace it, [rotate the token](#rotate-the-token).

| Field | Type | Required | Rule |
|---|---|---|---|
| `name` | string | no | Default: the endpoint key |

The key in the path must match the [key format](../reference/api.md).

### Create an action set

```bash
curl -X PUT "$BULLSHIP_URL/api/action-sets/disable-checkout" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{
    "name": "Disable checkout",
    "endpoint": "alertmanager",
    "enabled": true,
    "cooldown_seconds": 300,
    "service_account_id": 1,
    "filters": [
      {"attr": "status", "op": "eq", "value": "firing"},
      {"attr": "commonLabels.severity", "op": "eq", "value": "critical"}
    ],
    "actions": [
      {"type": "disable_flag", "project": "default", "env": "production", "flag": "new-checkout"}
    ]
  }'
```

```json
{"key":"disable-checkout","name":"Disable checkout","endpoint":"alertmanager","filters":[{"attr":"status","op":"eq","value":"firing"},{"attr":"commonLabels.severity","op":"eq","value":"critical"}],"actions":[{"type":"disable_flag","project":"default","env":"production","flag":"new-checkout"}],"service_account_id":1,"cooldown_seconds":300,"enabled":true,"last_fired_at":null,"problems":[]}
```

`PUT` creates or replaces the action set.

| Field | Type | Required | Default | Rule |
|---|---|---|---|---|
| `name` | string | no | the key | |
| `endpoint` | string | yes | | An existing signal endpoint |
| `filters` | array | no | `[]` | All must match. Empty matches every signal |
| `actions` | array | yes | | At least one. Each needs `type`, `project`, `env`, `flag` |
| `service_account_id` | number | yes | | Must have `state.write` for every action when the set is enabled |
| `cooldown_seconds` | number | no | `0` | 0 to 31536000 (365 days). 0 means no cooldown |
| `enabled` | boolean | no | `false` | A disabled action set does not run. It can be saved without a valid service account |

`type` is `enable_flag` or `disable_flag`. Each invalid field returns 400. So does a service account without permission when the set is enabled.

## Check an action set

An action set can break later, for example when somebody deletes the flag or takes the role from the service account. `problems` in the answer and in `GET /api/action-sets` lists each action that would fail now, and the Signals page marks such a set as "Broken" while it is enabled.

Send a payload to see whether the filters match it. This runs nothing, changes no flag and does not start the cooldown. "Check" on the Signals page fills in the newest payload of the endpoint.

```bash
curl -X POST "$BULLSHIP_URL/api/action-sets/disable-checkout/check" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"payload":{"status":"firing","commonLabels":{"severity":"warning"}}}'
```

```json
{
  "matches": false,
  "filters": [
    {"attr": "status", "op": "eq", "value": "firing", "matches": true},
    {"attr": "commonLabels.severity", "op": "eq", "value": "critical", "matches": false}
  ],
  "problems": []
}
```

`filters` tells for each filter whether it matches. The answer is 400 without a payload object and 404 for an unknown key.

## Filters

A filter has `attr`, `op` and `value`. Bullship turns the signal body into dot paths, with array items by index:

| Body | Path |
|---|---|
| `{"status":"firing"}` | `status` |
| `{"commonLabels":{"severity":"critical"}}` | `commonLabels.severity` |
| `{"alerts":[{"labels":{"service":"checkout"}}]}` | `alerts.0.labels.service` |

The operators are the [condition operators](../reference/evaluation.md#condition-operators) of flags, and they work the same way. A filter on a missing path does not match, also with `neq`. A JSON key that contains a dot can produce the same path as a nested value.

## Send a signal

```bash
curl -X POST "$BULLSHIP_URL/api/signals/alertmanager" \
  -H "Authorization: Bearer $SIGNAL_TOKEN" \
  -d '{"status":"firing","commonLabels":{"severity":"critical"}}'
```

```json
{"signal":1,"fired":["disable-checkout"]}
```

- The response is 202. `signal` is the id of the stored signal and `fired` lists the action sets that ran.
- Only the endpoint token works, in the `Authorization` header. An unknown endpoint, a wrong token and any other key all get 401 `unauthorized: invalid signal token`.
- The body must be a JSON object of at most 64 KiB, otherwise 400.
- The server does not limit the rate of signals.

## Alertmanager example

Store the endpoint token in a file that Alertmanager can read.

```yaml
route:
  receiver: bullship
receivers:
  - name: bullship
    webhook_configs:
      - url: https://flags.example.com/api/signals/alertmanager
        send_resolved: false
        http_config:
          authorization:
            credentials_file: /etc/alertmanager/bullship-token
```

Alertmanager sends `status`, `commonLabels`, `groupLabels`, `commonAnnotations` and `alerts`, so you can filter on paths such as `commonLabels.alertname`. It repeats a notification while an alert fires, so set `cooldown_seconds`.

## How an action set runs

1. Bullship stores the signal. It keeps the newest 100 signals of each endpoint.
2. It checks the enabled action sets of the endpoint in key order.
3. An action set whose filters match claims its cooldown. Within `cooldown_seconds` of the last run it is skipped. Concurrent signals fire it once.
4. The actions run in order, inside the request. Each checks the permission of the service account again.
5. An action changes only `enabled`. Rules and default stay. If the flag already has the wanted value, the result has `changed: false`.
6. Bullship records the run with status `ok`, or `failed` when any action failed, and writes an `action.run` [audit event](audit.md). The actor of the flag change is the action set.

A failed action is not retried and still uses the cooldown. The sender still gets 202, so it does not retry. Read the runs to find failures.

```bash
curl "$BULLSHIP_URL/api/action-sets/disable-checkout/runs" -H "Authorization: Bearer $TOKEN"
```

```json
[{"id":1,"action_set":"disable-checkout","at":"2026-12-24T19:27:38.216Z","signal_id":1,"status":"ok","results":[{"action":{"type":"disable_flag","project":"default","env":"production","flag":"new-checkout"},"changed":true}]}]
```

A failed action has an `error` string in its result. Bullship keeps the newest 100 runs of each action set. The [audit log](audit.md) has the older ones.

![Signals page with an endpoint, an action set and its last run](../assets/screenshots/signals.png)

## Rotate the token

Use "Rotate" on the Signals page, or call the API. The answer holds the new token once. By default the old token stops working at once.

```sh
curl -X POST "$BULLSHIP_URL/api/signal-endpoints/alertmanager/rotate" \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"keep_old_seconds":86400}'
```

`keep_old_seconds` keeps the old token valid while you update the sender, from 0 to 604800 (seven days). `old_token_until` in the answer and in the list shows when it ends. An endpoint has at most one old token: the next rotation ends the overlap of the one before. When a token leaked, rotate without `keep_old_seconds`.

## Delete

- `DELETE /api/action-sets/{key}` removes the action set and its runs.
- `DELETE /api/signal-endpoints/{key}` removes the endpoint and its signals. It returns 409 while an action set or an unfinished release plan uses the endpoint.
- Both return `{"ok":true}`, or 404 for an unknown key.

## HTTP API

| Method and path | Permission | Purpose |
|---|---|---|
| `POST /api/signals/{endpoint}` | Endpoint token | Send a signal |
| `GET /api/signal-endpoints` | Admin | List endpoints (`key`, `name`, `created_at`, `old_token_until`) |
| `PUT /api/signal-endpoints/{key}` | Admin | Create or rename an endpoint |
| `POST /api/signal-endpoints/{key}/rotate` | Admin | [Rotate the token](#rotate-the-token) |
| `DELETE /api/signal-endpoints/{key}` | Admin | Delete an endpoint |
| `GET /api/signal-endpoints/{key}/signals` | Admin | Newest 100 signals (`id`, `received_at`, `payload`) |
| `GET /api/action-sets` | Admin | List action sets and their `problems` |
| `PUT /api/action-sets/{key}` | Admin | Create or replace an action set |
| `POST /api/action-sets/{key}/check` | Admin | [Check an action set](#check-an-action-set) |
| `DELETE /api/action-sets/{key}` | Admin | Delete an action set |
| `GET /api/action-sets/{key}/runs` | Admin | Newest 100 runs |

Bullship stores signal bodies as sent. Do not put secrets in them.
