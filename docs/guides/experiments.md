---
title: Experiments
description: How to run an A/B test on a flag rule, send exposure and value events, read the results and ship a variant.
---
# Experiments

An experiment measures the [variants](../reference/evaluation.md#variants) of one rule of one flag in one environment. Your application reports which units saw which variant and what they did. Bullship compares each variant with a control variant.

You manage experiments on the [Experiments page](#experiments-in-the-web-ui) of the web UI or through the [HTTP API](#http-api). All SDKs send experiment events from a server: the [Go SDK](../sdks/go.md#go-sdk-and-experiments) by default, the [TypeScript SDK](../sdks/typescript.md#typescript-sdk-and-experiments) and the [other SDKs](../sdks/remote-clients.md#experiments-in-the-remote-evaluation-sdks) with the option `experiments`. With an [OFREP provider](../sdks/openfeature.md), the results count nothing until your application sends the events itself.

## Set up and run an experiment

1. Give the flag a rule with 2 to 10 variants that have a weight above 0.
2. Create the experiment in the UI or with `PUT /api/experiments/{key}`. It is a `draft`.
3. Start it.
4. Read the flag and record values with `track` of the SDK, or send [events](#send-experiment-events) yourself.
5. Read the [results](#results).
6. Stop it.
7. Ship a variant, or edit the flag yourself.

## Experiments in the web UI

The Experiments page lists the experiments of the projects you can see, with flag, environment, state and start date.

- **New experiment** saves a draft. You choose an environment, a flag, a rule with at least two variants, the control variant and 1 to 5 metrics, one of them primary.
- A draft can be edited, started or deleted.
- A running or stopped experiment shows a verdict for the primary metric, and for each metric a table of the variants and a chart of the difference from the control. **Refresh** reads new totals.
- The page warns about a bad sample ratio, about rejected events and about less than 7 days of data.
- **Stop** ends data collection. **Ship** then writes one variant to the rule, or creates a change request in a protected environment.

The Flags page marks a flag that has a running experiment.

## Experiment states

| State | Meaning | Allowed |
|---|---|---|
| `draft` | Not started. Variants and unit attribute follow the live rule | edit, start, delete |
| `running` | Accepts events. The rules are locked | stop |
| `stopped` | Final. Ignores events. Results stay | ship, delete |

A stopped experiment cannot start again. An experiment cannot change after it starts.

## Start conditions

Start returns 409 unless all of these hold:

- The experiment is a `draft`.
- Fewer than 20 experiments are running.
- No other experiment runs on the same flag in the same environment.
- The flag has no unfinished [release](release-templates.md) in the environment.
- The flag is enabled in the environment and has the rule.
- The rule has 2 to 10 variants with a weight above 0, and at most 10 variants in total.
- The control variant exists and has a weight above 0.

At start the experiment copies the variants of the rule and the unit attribute, which is the rollout `stickiness` or `userId`.

## Locks on a running experiment

While an experiment runs, these changes return 409. Change requests cannot bypass the lock: an apply ends in `failed`.

- Changing, adding, removing or reordering any rule of the flag in that environment. The one exception is a higher rollout percent on the experiment rule, with the same unit attribute.
- Clearing the flag state.
- Changing the conditions of a segment that the flag uses in that environment.
- Deleting the flag or moving it to another project.
- Deleting the environment.
- Starting a release on the flag in that environment.

These stay possible: disabling the flag, changing its `default`, raising the rollout percent, and renaming a segment.

## Find the variant of a unit

The SDKs find the variant themselves. Without them, an exposure event carries the variant position that your application served. Get it in one of these ways:

- Open the flag stream with `Bullship-Experiments: 1` and a server key. The [`experiments` event](../sdks/protocol.md#experiment-assignments-on-the-flag-stream) holds the experiment, unit and variant.
- Call the [single flag evaluate endpoint](flags.md#evaluate-flags). The reason `rule:0:variant:1` means rule 0, variant 1. Report an exposure only when the rule number equals the experiment `rule`.
- In Go, fetch `GET /api/environments/{env}/config` with a server key, decode it into `eval.Config` and call `EvaluateAssigned`. It returns the experiment key, the unit string and the variant when the context falls into a running experiment.

Evaluating all flags returns values without reasons.

The `unit` is the value of the unit attribute as a string, formatted as in [bucketing](../reference/evaluation.md#missing-stickiness-attribute). For example the number `42` becomes `"42"`.

## Send experiment events

`POST /api/experiment-events` accepts only a server key. An admin key gets 403. The key decides the environment, and a key limited to projects reports only for their experiments.

| Field | Type | Required | Limits |
|---|---|---|---|
| `id` | string | Yes | 32 lowercase hexadecimal characters. Choose a new random id per batch |
| `exposures` | array | No | |
| `values` | array | No | |

`exposures` and `values` together hold at most 1000 events. The body is at most 1 MiB.

| Event field | Type | In | Limits |
|---|---|---|---|
| `experiment` | string | both | Experiment key |
| `unit` | string | both | 1 to 128 bytes |
| `at` | integer | both | Unix time in milliseconds, above 0 |
| `variant` | integer | exposure | 0 to 9 |
| `metric` | string | value | Metric key of the experiment |
| `value` | number | value | Absolute value at most 1e12. Omitted means 0 |

A successful batch returns 204 with no body. A malformed batch returns 400 and stores nothing.

```sh
curl -X POST "$BULLSHIP_URL/api/experiment-events" \
  -H "Authorization: Bearer $SERVER_KEY" \
  -H "Content-Type: application/json" \
  -d '{"id":"4f1c2a9b8d7e6f50413223140a5b6c7d","exposures":[{"experiment":"pricing-test","unit":"user-42","variant":1,"at":1798140480000}],"values":[{"experiment":"pricing-test","metric":"purchase","unit":"user-42","value":1,"at":1798140480000}]}'
```

The server processes events as follows:

- A batch `id` that was already accepted for the environment in the last hour is ignored with 204. Retry a failed send with the same `id`.
- Events for an unknown, draft or stopped experiment, another environment, or a metric the experiment does not have are dropped without an error.
- An exposure whose `variant` differs from the variant the server computes for the unit is not counted. It adds to `mismatched` in the results.
- The server does not check rule conditions, segments or the rollout percent of an exposure. Send exposures only for units that the experiment rule served.
- The first exposure of a unit fixes its variant. Exposures come before values within a batch.
- A value counts only when its `at` is not earlier than the exposure of the unit. A value that arrives before the exposure waits for up to 10 minutes. At most 100,000 values wait.
- The server moves `at` into the last hour: older times count as one hour ago, future times as now.
- For a `conversion` metric only the first value event of a unit counts, and its number is ignored. For a `value` metric the numbers of a unit are added.
- An experiment counts at most 2,000,000 units. Later units are ignored.

## Results

`GET /api/experiments/{key}/results` returns running totals for each metric and each variant with a weight above 0.

| Field | Meaning |
|---|---|
| `status` | Verdict from the primary metric, or `bad_sample_ratio` |
| `sample_ratio` | p-value of a chi-square test of the exposed units against the variant weights. 1 for a draft |
| `mismatched` | Exposures rejected because of a wrong variant |
| `units` | Exposed units of the variant |
| `converted` | Units with at least one value event for the metric |
| `sum` | Sum over units. For a conversion metric it equals `converted` |
| `mean` | `sum` divided by `units`. For a conversion metric this is the conversion rate |
| `comparison` | Variant against control: `diff` of means, confidence bounds `low` and `high`, `relative` change and `significant`. `relative` is absent when the control mean is 0 |

| `status` | Meaning for a variant |
|---|---|
| `collecting` | Not enough data to compare |
| `no_difference_yet` | The interval includes 0 |
| `better` | Significant in the metric's `direction` |
| `worse` | Significant against the metric's `direction` |

The overall `status` is `better` if any variant is better on the primary metric, `collecting` if every comparison is collecting, `worse` if every variant is worse, and `no_difference_yet` otherwise. It is `bad_sample_ratio` when `sample_ratio` is below 0.001. Do not trust the results then: the exposures do not match the weights.

```sh
curl "$BULLSHIP_URL/api/experiments/pricing-test/results" -H "Authorization: Bearer $TOKEN"
```

```json
{
  "experiment": {
    "key": "pricing-test", "name": "Pricing page test", "project": "shop", "env": "production",
    "flag": "pricing-page", "rule": 0, "unit_attr": "userId", "control": 0,
    "variants": [{"value": "a", "weight": 500}, {"value": "b", "weight": 500}],
    "metrics": [{"key": "purchase", "kind": "conversion", "direction": "increase", "primary": true}],
    "state": "running",
    "created_at": "2026-12-24T19:27:42.273Z", "started_at": "2026-12-24T19:27:42.287Z"
  },
  "status": "better",
  "sample_ratio": 0.22262843497454377,
  "mismatched": 0,
  "metrics": [
    {
      "key": "purchase", "kind": "conversion", "direction": "increase", "primary": true,
      "arms": [
        {"variant": 0, "value": "a", "control": true, "units": 1566, "converted": 161, "sum": 161, "mean": 0.10280970625798212},
        {
          "variant": 1, "value": "b", "control": false, "units": 1635, "converted": 237, "sum": 237, "mean": 0.14495412844036698,
          "comparison": {"diff": 0.04214442218238486, "low": 0.006679567018186484, "high": 0.07760927734658324, "relative": 0.40992649153797944, "significant": true},
          "status": "better"
        }
      ]
    }
  ]
}
```

![Experiment page with two variants of a pay button and the result Better](../assets/screenshots/experiment.png)

## Statistics

- A comparison needs at least 100 exposed units in the control and in the variant, and a standard error above 0.
- The interval is a sequential confidence interval for the difference of means. You can read results at any time without raising the false positive rate. It is tuned to a sample of 5000 units.
- The error level is 0.05, divided by the number of variants compared with the control (Bonferroni correction).
- The standard error uses the separate variance of each group.
- Units without a value event count as 0 in the mean.
- Several metrics are not corrected against each other. Only the primary metric decides the overall status.

The code is `internal/experiment/stats.go`.

## Ship a variant

Ship writes the value of one variant into the experiment rule and removes the variants. The conditions, segments and rollout of the rule stay, so a rollout below 100 percent still limits the value. The experiment must be `stopped`.

The body field `variant` (integer, required) is the zero-based variant position.

```sh
curl -X POST "$BULLSHIP_URL/api/experiments/pricing-test/ship" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"variant":1}'
```

The response is the experiment. Without approval required, `shipped` holds the variant.

In a [protected environment](change-requests.md), ship creates a change request in `in_review`, and the response has `shipping` and `ship_request`. `shipped` is set when that request is applied with the variant. A rejected or cancelled request clears both. The title of the request counts variants from 1: `Experiment pricing-test: ship variant 2` ships `variant` 1.

| Status | When |
|---|---|
| 400 | `variant` is missing or does not exist |
| 409 | The experiment is not stopped, a ship request is pending, another experiment runs on the flag, or the rule no longer has the variants and unit attribute of the experiment |

## Data and limits

The server does not store unit ids. It stores 8 bytes of HMAC-SHA256 of the unit, with a random key per experiment. Rows per unit and the key are deleted 90 days after the stop. Totals stay, so results remain.

| Limit | Value |
|---|---|
| Running experiments | 20 |
| Variants in the rule | 2 to 10 |
| Metrics | 1 to 5 |
| Units per experiment | 2,000,000 |
| Events per batch | 1000 |
| Unit length | 128 bytes |

## HTTP API

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /api/experiments` | Signed in user or admin key | List experiments of visible projects |
| `PUT /api/experiments/{key}` | `state.write` in the environment | Create or replace a draft |
| `GET /api/experiments/{key}` | See the project | Read one experiment |
| `GET /api/experiments/{key}/results` | See the project | Read results |
| `DELETE /api/experiments/{key}` | `state.write` | Delete a draft or stopped experiment and its data |
| `POST /api/experiments/{key}/start` | `state.write` | Start |
| `POST /api/experiments/{key}/stop` | `state.write` | Stop. The flag does not change |
| `POST /api/experiments/{key}/ship` | `state.write` | [Ship a variant](#ship-a-variant) |
| `POST /api/experiment-events` | Server key | Send events |

An experiment in a project you cannot see returns 404. `start`, `stop` and `delete` return 409 when the state does not allow them.

### Create or replace a draft

| Field | Type | Required | Default | Limits |
|---|---|---|---|---|
| `name` | string | No | the key | At most 200 bytes |
| `env` | string | Yes | | |
| `flag` | string | Yes | | |
| `rule` | integer | No | `0` | Zero-based rule position |
| `control` | integer | No | `0` | Zero-based variant position, 0 to 9 |
| `metrics` | array | Yes | | 1 to 5, unique keys, exactly one `primary` |

| Metric field | Type | Required | Default |
|---|---|---|---|
| `key` | string matching `^[a-z0-9._-]{1,64}$` | Yes | |
| `kind` | `conversion` or `value` | Yes | |
| `direction` | `increase` or `decrease` | No | `increase` |
| `primary` | boolean | No | `false`. A single metric is primary |

The server checks the rule and the control variant at start, not on save. Returns 400 for invalid fields, 404 for an unknown flag or environment, and 409 when the experiment has started or the key belongs to an experiment you cannot see.

```sh
curl -X PUT "$BULLSHIP_URL/api/experiments/pricing-test" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"Pricing page test","env":"production","flag":"pricing-page","metrics":[{"key":"purchase","kind":"conversion","primary":true},{"key":"revenue","kind":"value"}]}'
```

```json
{
  "key": "pricing-test", "name": "Pricing page test", "project": "shop", "env": "production",
  "flag": "pricing-page", "rule": 0, "unit_attr": "userId", "control": 0,
  "variants": [{"value": "a", "weight": 500}, {"value": "b", "weight": 500}],
  "metrics": [
    {"key": "purchase", "kind": "conversion", "direction": "increase", "primary": true},
    {"key": "revenue", "kind": "value", "direction": "increase", "primary": false}
  ],
  "state": "draft",
  "created_at": "2026-12-24T19:27:42.273Z"
}
```

An experiment can also carry `started_at`, `stopped_at`, `shipped`, `shipping` and `ship_request`.

### Start and stop

```sh
curl -X POST "$BULLSHIP_URL/api/experiments/pricing-test/start" -H "Authorization: Bearer $TOKEN"
```

```sh
curl -X POST "$BULLSHIP_URL/api/experiments/pricing-test/stop" -H "Authorization: Bearer $TOKEN"
```

Both return the experiment. The [audit log](audit.md) records `experiment.created`, `experiment.updated`, `experiment.started`, `experiment.stopped`, `experiment.shipped` and `experiment.deleted`.
