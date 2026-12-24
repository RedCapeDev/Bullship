---
title: Design decisions
description: The decisions behind Bullship and the reason for each, grouped by topic.
---

# Design decisions

Each row is a decision that is in force. Change a row in the same pull request that changes the decision.

## Storage and process

| Decision | Reason |
|---|---|
| Go + Svelte + SQLite stack | Single binary, easy self-hosting, no external services |
| Pure-Go SQLite driver (`modernc.org/sqlite`) | No CGO, simple cross-builds |
| Whole dataset in memory, SQLite as the durable copy | Fast reads. Fits thousands of flags |
| Ordered migrations with `PRAGMA user_version` | All pending steps run in one transaction at start. A newer database is refused, and existing steps are never edited |
| One replica, on purpose; a StatefulSet, not a Deployment | SQLite has one writer and each process keeps its own copy in memory. A StatefulSet never runs two pods with one identity, and its PVC survives `helm uninstall` |
| Keep SQLite on Kubernetes | A PVC with `ReadWriteOnce`, `synchronous(FULL)` and a file lock are enough for one pod; an external database would break "one binary, one file" |
| Reliability comes from the clients, not from server replicas | SDKs keep the last flags, reconnect with jittered backoff, and applications gate readiness on the first config. An outage means "no changes", never "wrong values" |
| Evaluation never waits on disk | A separate writer mutex holds SQLite writes; the read lock covers only the in-memory swap |
| Migrations run at start, no Helm hook Jobs | One pod and one transaction per start; a hook would need the volume the pod holds |
| Backup and restore are subcommands; restore is staged and applied at the next start | The image has no shell, and the server holds the data in memory, so the file cannot change under it |
| In-memory state changes happen after the transaction commits | Scheduled handlers use the supplied transaction and scheduler after-commit callbacks, so failed jobs cannot publish uncommitted state |
| Scheduled jobs hold the Store write lock through their after-commit callbacks | Commits and in-memory swaps happen in the same order, so a concurrent write cannot leave stale state in memory |
| Operations use the standard library only | `log/slog`, `http.ResponseController` and a hand-written metrics endpoint need no dependency |

## Flags and evaluation

| Decision | Reason |
|---|---|
| Flag values are arbitrary JSON | Covers toggles, config and variants uniformly |
| Flag definitions global, state per environment | Same flag, independent rollout per environment |
| Environment in the URL path | Explicit, cache-friendly, easy for SDKs |
| Flag keys stay globally unique; project is a column on the definition (evaluate routes are project-free) | Evaluation and SDK routes keep their shape; moving a flag is a `PUT` with another `project` |
| Shared `eval` package with immutable `eval.Config` snapshots | Server evaluation, config distribution and Go SDK evaluate through identical code and produce identical results |
| Compiled `regex` patterns are cached in an immutable map of at most 1000 patterns | Evaluation reads a cached pattern without a lock |
| OpenFeature support is OFREP on the server, not own providers | The community providers work in any language and the Bullship SDKs stay unchanged. Server and client keys only, because the key names the environment |
| The OFREP `ETag` is a hash of the answer | It needs no version state |
| Sentinel errors map to HTTP status in one place (`reply`) | `ErrInvalid`/`ErrNotFound`/`ErrConflict` give 400/404/409, anything else 500; handlers stay thin |

## SDKs and streams

| Decision | Reason |
|---|---|
| The TypeScript SDK reads streams with `fetch`, not `EventSource` | The same code runs in browsers and Node without a polyfill, and it can send headers |
| The Go SDK is a package of the server module | The server and the SDK share the `eval/` package without a second release |
| The Go and TypeScript SDKs can store the last config or values, only when you ask | An application can start during an outage. A stored copy is never used after a 401 or 403 |
| The stream context travels in the `Bullship-Context` header | A URL, with the user attributes in it, ends up in proxy and ingress logs |

## Credentials and deployment

| Decision | Reason |
|---|---|
| In-memory SHA-256 hash lookup for active API keys | Evaluate and stream paths never touch disk for authentication |
| Secrets arrive as files; the chart never generates one | A file does not show in `/proc/<pid>/environ`; `auth.existingSecret` keeps the token out of Helm values and history |
| API keys can come from Secrets (`staticKeys`) | An application chart and Bullship share one Secret, so an install needs no click in the UI |
| Licence: Apache-2.0 for server, chart and SDKs | Companies that ban AGPL can adopt it, and a chart meant to be embedded in other charts lives on adoption |

## Audit and change control

| Decision | Reason |
|---|---|
| Domain audit events commit atomically with the change | A failed event insert rolls back the mutation; pipeline and domain events share the `events` table |
| One shared durable scheduler | One worker runs one-shot jobs and periodic tasks, and handlers use its transaction |
| Audit export uses keyset batches | The SQLite pool has one connection; bounded reads close before response writes so slow clients do not block writers |
| Change request apply is all-or-nothing with state versions | Capture versions at request creation and validate all targets before applying; a savepoint rolls back partial writes |

## Insights and signals

| Decision | Reason |
|---|---|
| Counters are a `sync.Map` of atomics, drained by swapping each to zero; entries are never deleted | Deleting an entry could lose the count of a concurrent increment that already holds it |
| Connected clients are tracked in memory only | The list is a live view; storing it would add writes for no lasting value |
| Action sets bypass change requests | A kill switch cannot wait for an approval. Only an admin can create a set, and every run is audited |
| The cooldown is claimed with one `UPDATE` in SQLite | The claim is atomic for concurrent signals and survives a restart |
| Features consume signals through `App.OnSignal` | Safeguards need the payload, not a second inbound route |

## Releases and experiments

| Decision | Reason |
|---|---|
| Release plans are rows plus a durable job, not in-memory timers | A timed step survives a restart |
| A safeguard is a signal or a threshold query to the configured Prometheus; Bullship computes no metrics | Alerting systems push signals, and a simple threshold needs no alert rule. No user chooses the URL |
| Only an admin can add a query safeguard | A query can read everything in the configured Prometheus |
| A release rollback bypasses change requests | An emergency stop cannot wait for an approval. It only restores a state that was live, and only if nobody changed the flag since |
| A release never overwrites a change made outside it | A kill switch or a manual edit must survive a later timer. Stop ends the plan without a write |
| The rules of a running experiment are locked, also for approved change requests | A changed rule, value or segment mixes users between variants and makes the result wrong. Disabling the flag, changing its default and raising the rollout percent stay possible |
| An experiment stores an HMAC of the user id with a random salt per experiment | No raw user id on disk, and ids cannot be joined across experiments. The salt is deleted with the rows per user, 90 days after the stop |

## Access

| Decision | Reason |
|---|---|
| A caller can give only rights that the caller has in the same place | Otherwise `user.manage`, `apikey.manage` or `project.manage` would be equal to the `admin` role |
| Taking rights away is not limited in the same way | Someone who removes accounts or revokes a leaked key must not wait for an admin |
| Only an admin can create an API key for all projects | The key would also read private projects that are created later |

## Webhooks, code references and MCP

| Decision | Reason |
|---|---|
| The `events` table is the webhook queue, and each webhook keeps its position | No second queue. An event and its delivery cannot disagree, and a slow receiver loses nothing within the limits |
| Webhook secrets and URLs are stored readable | The server needs both to send |
| Only the admin root role manages webhooks | A webhook sends events of all projects, private ones too |
| `bullship refs` uploads paths and line numbers, never source text | The server does not need the code |
| MCP tools call the HTTP routes, not the store | One more JSON round trip, but permissions, change requests, limits and audit stay in one place |

## Pipelines

| Decision | Reason |
|---|---|
| A pipeline container step is a Kubernetes Job | Steps need isolation and any image. Kubernetes already gives both |
| The Kubernetes API is called with `net/http`, without `client-go` | Four calls do not justify a large dependency. The chart grants a Role per namespace, never cluster-wide rights |
| A pipeline version is immutable. A save creates the next version | A run and a `subflow` block name a version, so a running pipeline never changes |
| One engine goroutine per run, with step state in SQLite | After a restart the engine resumes runs and attaches to Jobs by name |

## Rejected dependencies

There is no ORM, no HTTP router, no `client-go` and no Prometheus client library. A new dependency in Go, the UI or an SDK needs the agreement of the maintainer.
