---
title: Architecture
description: The packages of the Bullship server, how it starts, how a write reaches the SDKs and which rules keep it correct.
---

# Architecture

## System overview

```text
 browser, CI ----HTTP----> +-------------------- bullship pod --------------------+
                           | routes -> Store (memory) <-> SQLite file on a volume |
 applications <----SSE---- | broker -> streams        scheduler, pipeline engine  |
                           +------------------------------------------------------+
                                             |
                                             +--> Kubernetes API, Prometheus, webhook receivers (optional)
```

One process owns one SQLite file. All flag reads come from memory. SQLite is the durable copy. There is no second replica, external database, cache or queue.

## Quality goals

| Priority | Goal | Meaning |
|---|---|---|
| 1 | Small to host | One binary, one file, no required external service |
| 2 | Open source | No paid tier and no artificial limits |
| 3 | Predictable evaluation | The read path uses memory and never waits for the disk |
| 4 | API first | The web UI uses the same HTTP API as every other client |

## Packages of the Go server

| Path | Responsibility |
|---|---|
| `cmd/bullship/` | `main()`, subcommands including `refs`, JSON logs, Go memory limit from the cgroup |
| `eval/` | Pure evaluation: rules, operators, segments, rollouts, variants, explanations, `eval.Config`. Shared with the Go SDK |
| `internal/config/` | All `BULLSHIP_*` variables, checked at start |
| `internal/database/` | File lock, connection, migrations, backup and restore |
| `internal/store/` | Flags, environments, projects, segments, change requests and experiments in memory and SQLite, code references, and the broker for streams |
| `internal/auth/` | Admin token, API keys, users, sessions, OIDC, service accounts, roles, groups |
| `internal/audit/` | Actor in the request context and audit event writes |
| `internal/scheduler/` | One worker for periodic tasks and durable one-shot jobs |
| `internal/experiment/` | Experiment statistics |
| `internal/server/` | HTTP routes, streams, OFREP, the MCP server, insights, signals, release plans, webhooks, probes, metrics |
| `internal/pipeline/` | Pipeline graphs, blocks, run engine, plan preview |
| `internal/kube/` | Small `net/http` client for Jobs, pods and logs |
| `internal/monitor/` | Prometheus queries and pod parsing |
| `internal/outbound/` | HTTP client that refuses blocked addresses, for pipelines and webhooks |
| `web/` | Svelte UI. `web/embed.go` embeds the built files |
| `sdk/` | The eight SDKs. The Go SDK uses the `eval/` package |
| `charts/bullship/` | Helm chart |

`server` imports the other packages. `eval/` imports nothing from `internal/` and does no I/O.

## Startup order

1. Read and check the configuration. A bad value stops the process with a message.
2. Lock `<db>.lock`, so that a second server on the same file does not start.
3. Swap in a file staged by `bullship restore`. The old database stays as `<db>.before-restore`.
4. Open SQLite and run the pending migrations in one transaction.
5. Load flags, environments, projects, segments and credentials into memory.
6. Start the scheduler, the pipeline engine, the query safeguard checks and webhook delivery.
7. Listen.

On SIGTERM the server ends the streams, finishes requests in flight, stops the engine and the scheduler, writes the remaining evaluation counts and closes the database.

## Write path of a flag change

1. The handler checks the permission of the caller.
2. The store takes the writer lock.
3. One SQLite transaction writes the change and its audit event.
4. After the commit, the store swaps the new snapshot into memory.
5. The broker wakes the streams of the environment.
6. Each stream evaluates or reads the new snapshot and sends one event.

If the transaction fails, memory does not change and no stream is woken. Readers hold a separate lock only for the swap in step 4, so a slow disk does not delay evaluation.

## Stream delivery

A stream subscribes to the broker before it reads its first snapshot, so a change in between is not lost. Wake-ups are merged: a slow client gets the latest state, not every state in between, and never blocks a writer. The config of a snapshot is encoded once for each set of projects, and all config streams send the same bytes. The [wire protocol](../sdks/protocol.md) has the events and heartbeats.

## Background work

| Task | Interval | Effect |
|---|---|---|
| `audit.purge` | 24 hours, and at start | Deletes audit and login events past the retention |
| `logs.purge` | 24 hours, and at start | Removes the step logs of finished pipeline runs beyond the newest 100 of each pipeline |
| `insights.flush` | 1 minute | Writes evaluation counts to SQLite |
| `insights.rollup` | 1 hour | Moves hourly counts older than 30 days to daily rows, deletes days older than 400 days |
| `experiments.purge` | 10 minutes | Deletes expired experiment rows |
| Scheduled change request | at its due time | Applies the request |
| `release.advance` | at its due time | Writes the next milestone of a release plan |
| Query safeguard checks | 30 seconds, when Prometheus is set | Runs the queries of unfinished plans, outside any transaction |
| Webhook delivery | when events wait | One goroutine reads the `events` table as a queue and sends from the position of each webhook. No transaction is open during a request |

One-shot jobs are rows in SQLite. A job that was due while the server was down runs after the start.

## Rules that keep the server correct

- Evaluate, stream and OFREP routes read memory only.
- There is one SQLite connection. Code closes a result set before the next query, and inside a transaction uses only that transaction.
- Commit first, then change memory and publish.
- A change and its audit event share one transaction.
- Flag state changes go through the store, which enforces change requests and experiment locks.
- Errors map to HTTP status codes in one place, `reply` in `internal/server/respond.go`.

[Design decisions](decisions.md) has the reasons. [Known limits](limits.md) has the costs.

## Continuous integration and release

`.github/workflows/ci.yml` runs on each pull request and on `develop`: Go formatting, vet and race tests, the UI type check, SDK tests, chart lint and schema checks, an end-to-end test on a kind cluster, and the check that every commit is signed off. `.github/workflows/security.yml` runs the vulnerability scans.

A push to `main` runs `.github/workflows/release.yml`. It runs `ci` and `security` on that commit. If they pass and the version in `Chart.yaml` has no tag yet, it publishes the image for `linux/amd64` and `linux/arm64` and the chart to `ghcr.io`, both signed with cosign. Then it creates the tag `vX.Y.Z` and a GitHub release with the text of that version in `CHANGELOG.md`. If the version has a tag, it publishes nothing.
