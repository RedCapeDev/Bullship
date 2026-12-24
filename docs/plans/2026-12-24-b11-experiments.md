# B11 Experiments (A/B Test Results) Implementation Plan

**Goal:** A team starts an experiment on a rule with variants, sends conversion events from its services, and reads in Bullship which variant won. Everything stays in the one binary and the one SQLite file.

**Architecture:** `internal/experiment` holds the statistics. The model and the ingest live in `internal/store`, because the lock and the marker need the Store's maps and its write lock. `internal/server/experiments.go` exposes them. A running experiment adds a small marker to the flag in `eval.Config`. The Go SDK, and the TypeScript SDK on a server, send the first exposure of each user when the application reads the flag, and send values through `Track`. The server stores one row per user and keeps running totals in the same transaction, so results never scan the user rows.

**Precondition:** B8, B9 and B10 have merged for the schema step, which is migration 16. The statistics and the `eval` change need only B8. B8 has merged (`Scheduler.Every`, SDK metrics flush, SDK identity headers), and so has the bucket fix from PR 31.

## Decisions

| # | Decision | Reason |
|---|---|---|
| E1 | Exposure is recorded when the application reads the flag, never from a stream snapshot or `EvaluateAll` | A snapshot evaluates every flag, so it would count users who never saw the variant |
| E2 | Server keys only in this version | A browser key is public, so anyone could forge results |
| E3 | The server computes the variant from the unit with the same `eval` bucket and compares it with the one the SDK sent | A mismatch means an old SDK with other bucketing. The event is dropped and counted, and the result page shows it |
| E4 | Totals (`units`, `converted`, `sum`, `sum_sq`) are updated in the ingest transaction | In a trial, grouping 1 million user rows took 1.4 s on the only database connection. Reading totals costs one row per variant |
| E5 | Sequential confidence intervals by default (asymptotic confidence sequence, `N* = 5000`) | People look at results before the end. See the simulation below |
| E6 | The user identifier is stored as the first 8 bytes of HMAC-SHA256 with a random salt per experiment | No raw user id on disk, and ids cannot be joined across experiments |
| E7 | Rules, values, weights and stickiness are locked while the experiment runs. Raising the rollout percent and disabling the flag stay allowed | Other changes mix users between variants. A kill switch must always work |
| E8 | Shipping the winner is a separate action and goes through B7 change requests where the environment requires them | Stopping the measurement is safe. Changing what users get is not |

**Simulation behind E5** (4000 runs, up to 40,000 users, a look every 500 users, alpha 5%):

| Case | z test, checked at every look | z test, checked once at the end | Sequential, checked at every look |
|---|---|---|---|
| No difference, 5% conversion | 36.3% declared a winner | 4.9% | 2.3% |
| No difference, revenue, 5% buyers | 34.8% declared a winner | 5.0% | 1.7% |
| Real difference, 5% and 6% conversion | 99.6% found it | 99.1% | 92.1% found it |

The price is an interval about 1.55 times wider than a z interval at 5,000 users and 1.64 times wider at 40,000.

## Global Constraints

- No new Go or npm dependency. Statistics use `math` only.
- The evaluation path takes no new lock and does no disk I/O.
- Schema change is one appended element of `migrations`.
- No comments in code. Errors wrap the `store` sentinels.
- Commits are authored by Greg with a sign-off.
- Limits: 20 running experiments, 2 to 10 variants, 1 to 5 metrics, 2 million units per experiment, 1000 events per batch, 1 MiB per batch, 128 bytes per unit.
- Gates per task: `go vet ./... && go test -race ./...`. UI tasks add `npm run check && npm run build` in `web`. The TypeScript SDK task adds `npm test` in `sdk/js`.

## SDK compatibility

Every wire change is additive. An older Go SDK ignores the new `experiment` field and keeps evaluating correctly, but reports nothing. A new Go SDK with an older server sees no running experiment and sends nothing. The six other SDKs never ask for the `experiments` event. Their users are missing from the results, so the start form warns when such clients are connected to the environment. Buckets must not change in a release while an experiment runs.

## Review Focus

1. A batch sent twice after a timeout must not count twice.
2. A conversion that arrives before its exposure, from another instance, must be counted. A conversion that happened before the exposure must not.
3. Running totals must equal totals recomputed from the user rows, also under concurrent batches.
4. Every write path to a locked state must be refused: direct edit, change request apply, scheduled apply, release plan, signal action other than disable, pipeline flag block, segment edit, flag move, flag or environment delete.
5. A failure of the experiment endpoint must never change what a flag returns, block the application, or grow SDK memory without limit.

---

## Task 1: Statistics

**Files:** create `internal/experiment/stats.go`, `stats_test.go`.

```go
type Arm struct{ Units, Converted int64; Sum, SumSq float64 }
type Comparison struct{ Diff, Low, High float64; Relative *float64; Significant bool }
func Compare(control, treatment Arm, alpha float64) (Comparison, bool)
func SampleRatio(units []int64, weights []int) float64
```

- Mean is `Sum/Units` over all exposed units, so a unit with no event counts as 0. Variance uses the sample formula. `SE = sqrt(v0/n0 + v1/n1)`.
- Half width, with `N = n0 + n1`: `SE * sqrt(N) * sqrt(2(N*r2 + 1)/(N*N*r2) * ln(sqrt(N*r2 + 1)/alpha))`, where `r2 = (-2 ln(alpha) + ln(-2 ln(alpha) + 1)) / 5000`. Source: [GrowthBook, sequential testing](https://docs.growthbook.io/statistics/sequential), which cites Waudby-Smith et al.
- `Compare` returns false below 100 units in either arm or when `SE` is 0. `Relative` is nil when the control mean is 0.
- With several treatments the caller passes `alpha / (variants - 1)`.
- `SampleRatio` is a chi-square test against the weights. Variants with weight 0 are left out of the test, and any unit in one gives p = 0.

**Tests:** hand-computed intervals, chi-square against published table values for 1 to 9 degrees of freedom, all limits above, and a seeded simulation of 500 A/A experiments with 40 looks each that must declare a winner in at most 5%.

## Task 2: Schema and repository

**Files:** append one migration; create `internal/store/experiments.go`, `experiment_events.go`, `experiments_test.go`.

- `experiments(id INTEGER PRIMARY KEY AUTOINCREMENT, key TEXT UNIQUE, name, env, flag, rule, unit_attr, control, variants, metrics, salt, state, created_at, started_at, stopped_at, shipped, shipping, ship_request, mismatched, purged)`, and a unique index on `(env, flag) WHERE state = 'running'`. The numeric id keeps old rows apart from a new experiment with the same key. The project comes from the flag. `metrics` is JSON with `key`, `kind` (`conversion` or `value`), `direction` (`increase` or `decrease`) and `primary`.
- `experiment_units(experiment, unit, variant, exposed_at, PRIMARY KEY(experiment, unit)) WITHOUT ROWID`.
- `experiment_values(experiment, metric, unit, n, sum, PRIMARY KEY(experiment, metric, unit)) WITHOUT ROWID`.
- `experiment_totals(experiment, metric, variant, units, converted, sum, sum_sq, PRIMARY KEY(experiment, metric, variant))`. `metric` is the position in `metrics`. The row with metric -1 holds the number of exposed units.
- `experiment_pending(id INTEGER PRIMARY KEY, experiment, metric, unit, value, at)`: values with no exposure yet, kept 10 minutes, at most 100,000 rows.
- `experiment_batches(id TEXT PRIMARY KEY, at)`: batch ids, kept 1 hour.
- `experiment_purges(experiment INTEGER PRIMARY KEY)`: experiments whose rows per user must go. They are deleted in parts of 5000 rows.

States are `draft`, `running` and `stopped`. A stopped experiment cannot start again. `Start` copies the rule's variants and `unit_attr` (the rollout stickiness, or `userId`). It refuses a disabled flag, a rule without variants, and an environment where the flag already has a running experiment.

**Ingest, one transaction per batch:** ignore a known batch id; insert new exposures; move matching pending values; apply values with `at >= exposed_at`. For a conversion, a unit counts once. For a value, the unit sum goes from `s` to `t` and the total changes by `t - s` and `t*t - s*s`. Event times are limited to the last hour up to now. The write takes the same writer lock as the other store writes.

**Tests:** Review Focus 1, 2 and 3, the unit limit, retention, and a restart in the middle of an experiment.

## Task 3: Marker in `eval` and the lock

**Files:** modify `eval/config.go`, `eval/rollout.go`, `internal/store/store.go`, and `internal/store/changerequests.go` for the conflict outcome.

```go
type Experiment struct{ Key string `json:"key"`; Rule int `json:"rule"`; UnitAttr string `json:"unit_attr"`; Metrics []string `json:"metrics"` }
type Assignment struct{ Experiment, Unit string; Variant int }
func (c *Config) EvaluateAssigned(key string, ctx map[string]any) (json.RawMessage, string, *Assignment, bool)
func (f Flag) VariantFor(rule int, unit string) (int, bool)
```

- `eval.Flag` gains `Experiment *Experiment` with `omitempty`, set by the store for running experiments only. `Evaluate` keeps its signature and result.
- A segment used by the experiment's rule counts as part of the rule: its conditions are locked too, because a changed segment changes who enters the test.
- The check for E7 sits in `Store.PutStateTx`, `ClearStateTx`, `PutFlag` (a move to another project), `PutSegment`, `DeleteSegment`, `DeleteFlag` and `DeleteEnv`, which all write paths use. It returns `ErrConflict` naming the experiment. The change request bypass does not skip it.
- A B10 release plan cannot start on a flag and environment with a running experiment, and the other way round.

**Tests:** table over every row of Review Focus 4, and `EvaluateAssigned` agreeing with `Evaluate` for 10,000 contexts.

## Task 4: API

**Files:** create `internal/server/experiments.go`, `experiments_test.go`; modify `server.go`.

| Route | Access |
|---|---|
| `GET /api/experiments`, `GET /api/experiments/{key}` | users who can see the project |
| `PUT`, `DELETE /api/experiments/{key}` | `state.write` in the environment; edit only as a draft, delete only when not running |
| `POST /api/experiments/{key}/start`, `/stop` | `state.write` in the environment |
| `POST /api/experiments/{key}/ship` with `{"variant": 1}` | `state.write`; only when stopped; writes the state or creates a change request |
| `GET /api/experiments/{key}/results` | users who can see the project |
| `POST /api/experiment-events` | server key; the environment and projects come from the key |

Event batch:

```json
{"id":"<32 hex>","exposures":[{"experiment":"checkout-cta","unit":"42","variant":1,"at":1798132800000}],
 "values":[{"experiment":"checkout-cta","metric":"purchase","unit":"42","value":129.0,"at":1798132860000}]}
```

A malformed batch gives 400 and stores nothing. Events for an unknown or stopped experiment are skipped, so a late SDK does not retry forever. Values must be finite.

Results hold the arms, one comparison per treatment and metric, the sample ratio p value, the number of mismatched events and one `status`:

| Status | When |
|---|---|
| `bad_sample_ratio` | p < 0.001. No verdict is shown |
| `collecting` | fewer than 100 units in an arm |
| `no_difference_yet` | the interval of the primary metric contains 0 |
| `better`, `worse` | the interval does not contain 0, read with the metric direction |

The UI recommends at least 7 days, because behaviour differs by weekday. Start, stop, ship, edit and delete write audit events. Retention runs in `Scheduler.Every`: unit and value rows go 90 days after stop, totals stay.

**Tests:** permissions, private projects, a key for another project or environment, limits, each status, and shipping in a protected environment.

## Task 5: Go SDK

**Files:** create `sdk/go/experiments.go`, `experiments_test.go`; modify `sdk/go/client.go`.

- `Value` uses `EvaluateAssigned` and queues the first exposure of each experiment and unit. A set of the last 10,000 pairs removes repeats, and the server ignores the rest.
- `func (c *Client) Track(metric string, ctx map[string]any, value float64)` queues one value for each running experiment that lists the metric and whose unit attribute is in `ctx`.
- The queue holds 10,000 events and drops new ones when full, reported through `OnError` at most once a minute. A flush runs every 10 seconds, at 500 events, and in `Close` with a 5 second limit. A retry sends the same batch id.
- `Options.DisableExperiments` turns it off.

**Tests:** Review Focus 5 with a server that returns 500 or hangs, one exposure for repeated reads, no event without a running experiment, the final flush, and a full round trip against the real server.

## Task 6: TypeScript SDK on a server

**Files:** modify `sdk/js/src/index.ts`, `internal/server/stream.go`; tests on both sides.

- With the option `experiments: true` the SDK sends `Bullship-Experiments: 1`. For a server key the stream then also sends an `experiments` event: `{"<flag>":{"experiment","unit","variant","metrics"}}`. Without the header the stream does not change.
- `isEnabled` and `getValue` queue the exposure. `track(metric, value?)` uses the units of the current context.
- Limits, retries and batch ids match the Go SDK. `close()` sends what is left.

**Tests:** the stream is byte for byte the same without the header, a client key gets no `experiments` event, `setContext` changes the unit, and all of Review Focus 5.

## Task 7: UI

**Files:** create `web/src/pages/Experiments.svelte`; modify `api.ts`, `App.svelte`, `Flags.svelte`.

- List with state, flag, environment, start date and status.
- Form: flag, environment, rule with variants, control variant, metrics with one marked as primary.
- Result: a plain sentence first, for example "Variant B raises purchase by 0.8 percentage points (interval 0.2 to 1.4)". Below it, one table and one interval chart with a zero line per metric. Warnings for a bad sample ratio, mismatched events and less than 7 days.
- A flag with a running experiment shows a lock with a link to it.

**Check:** browser run against the real binary with a script that sends 4,000 users with a real difference, in light and dark theme.

## Task 8: Load check and docs

- Measure ingest of 1 million exposures and 1 million values, and the longest wait of a flag save during it. Target: under 100 ms. If it is missed, commit in smaller parts.
- Update `docs/arc42.md` (blocks, runtime, ADR rows for E1 to E8, risks, glossary), the SDK readmes, `docs/IMPLEMENTATION_STATUS.md` and the milestones index.

## Order and pull requests

1. Task 1 and the `eval` part of task 3.
2. Task 2, the lock from task 3 and task 4.
3. Task 5.
4. Task 6.
5. Tasks 7 and 8.

Tasks 1, 3 (the lock) and the ingest part of 2 need the strongest model, because mistakes there give wrong results without an error. Task 6, the form and list of task 7, and the docs fit a smaller model, with a review of each.

## Not in this version

Browser events, bandits, CUPED, Bayesian results, exclusion groups, holdouts, ratio metrics, and export to a warehouse.
