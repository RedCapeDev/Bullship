# Bullship: Architecture Documentation (arc42)

> Living document. Sections describe what **exists today** unless marked *(planned)*. Update a section in the same change that alters it. `TBD` means not decided yet, do not invent content.

Kubernetes rebuild, its decisions and its test results: [k8s-rebuild-plan.md](k8s-rebuild-plan.md). Operations: [operations.md](operations.md). The original PRD and plans are not in this repository.

---

## 1. Introduction and Goals

### 1.1 Requirements overview
Bullship is an open-source, self-hosted feature-management tool for DevOps / platform teams, modelled on Unleash. It decouples code deployment from feature release: code can be merged and deployed with features turned off or restricted to selected users.

Capabilities in scope for the MVP (see PRD for status):
- Feature flags and per-environment configuration
- Segments (reusable targeting groups)
- Audit log
- SDKs
- Progressive rollouts and A/B testing
- Instant rollbacks and kill switches

### 1.2 Quality goals
| Priority | Goal | Meaning |
|---|---|---|
| 1 | Lightweight to self-host | One binary, one SQLite file, no external services |
| 2 | Fully open source | No enterprise tier, no artificial limits on projects or users |
| 3 | Fast, predictable flag evaluation | Read path served from memory, never blocked by disk |
| 4 | Technical and integrated | Built for engineers, API-first; UI is a client of the API |

### 1.3 Stakeholders
| Role | Expectation |
|---|---|
| Platform / DevOps team (primary) | Cheap, self-hostable, no licence barrier, safe releases |
| Application developers | Simple SDK, clear evaluation semantics |
| Operators | Easy deploy, backup (one file), low resource use |
| Contributors | Small, readable codebase |

---

## 2. Constraints

| Constraint | Detail |
|---|---|
| Stack | Go (backend), Svelte 5 + Vite + TypeScript (UI), SQLite (storage) |
| SQLite driver | `modernc.org/sqlite`, pure Go, no CGO, easy cross-compilation |
| Licensing | Apache-2.0 for the server, the chart and the SDKs (ADR 7) |
| Deployment | Single self-hosted binary with the UI embedded; the supported install is the Helm chart, one pod |
| Budget / team | Small project, minimal dependencies preferred |

Convention: a simplification with a known limit is listed in section 11 with the limit and the way to lift it.

---

## 3. Context and Scope

### 3.1 Business context
```
 Operator / Dev ──(browser)──▶ ┌──────────────┐ ◀──(SDK / HTTP)── Application services
                               │   Bullship   │
 CI / scripts ───(REST API)──▶ └──────────────┘
```
| Partner | Interaction |
|---|---|
| Operator / developer | Manages flags, environments, segments through the web UI |
| Application services | Fetch flag values (evaluate with a context) via SDK or HTTP |
| CI / automation | Manages flags through the REST API |

### 3.2 Technical context
| Interface | Protocol | Notes |
|---|---|---|
| Management + evaluation API | HTTP/JSON under `/api/`; bearer-key authentication (`Authorization: Bearer <token>`); admin keys manage, server/client evaluate | Server and client keys are environment- and project-scoped |
| Config and config stream | HTTP/JSON (`GET /api/environments/{env}/config`) & SSE (`.../config/stream`) | Server keys only; pushes `eval.Config` snapshot once on connect and after every change |
| Live flag stream | SSE: `GET /api/environments/{env}/stream`; the context is base64 JSON in the `Bullship-Context` header, or `?context=<JSON>` for `EventSource` | `event: flags` with the evaluated map on connect and after each change; `: ping` every 25 s; server/client keys; `?key=` takes client keys only |
| Evaluation metrics | HTTP/JSON: `POST /api/metrics` with `{"buckets":[{"flag","reason","count"}]}` | Server keys only; at most 1000 buckets, 204 on success. The environment comes from the key |
| Insights | HTTP/JSON: `GET /api/insights/flags/{key}`, `/sparklines`, `/clients`, `/stale` | Management reads, filtered by project visibility |
| Client identity | Request headers `X-Bullship-App`, `X-Bullship-Instance` and `User-Agent` | Optional; used only for the connected clients list |
| Signals | HTTP/JSON: `POST /api/signals/{endpoint}` with a JSON object of at most 64 KiB and the endpoint token as bearer token | For Alertmanager and other webhooks. 202 with the signal id and the keys of the action sets that fired |
| Release templates and plans | HTTP/JSON: `GET /api/release-templates`, `PUT` and `DELETE /api/release-templates/{key}`; `GET`, `POST` and `DELETE /api/environments/{env}/flags/{key}/release`, `POST .../release/{advance,pause,resume,rollback}` | Template writes need the `admin` root role or an admin key. Plan reads follow project visibility; every plan write needs `state.write` on the flag's project and the environment |
| Web UI | Static files served from `/` | Embedded in the binary (`go:embed all:dist` in `web/embed.go`); login with admin token |
| CORS | HTTP preflight (`OPTIONS`) & headers | Configured via `BULLSHIP_CORS_ORIGINS`; evaluate and stream routes only; allows `Authorization` and `Bullship-Context`, exposes `Retry-After` |
| Storage | Local SQLite file | Path from `BULLSHIP_DB` (default `bullship.db`; `/data/bullship.db` in the image) |
| Listen | TCP | `BULLSHIP_ADDR` (default `:8080`) for UI, API and the probes `/livez`, `/readyz`; `BULLSHIP_METRICS_ADDR` (off by default) for Prometheus `/metrics`, no authentication |
| Admin credential | File or environment | `BULLSHIP_ADMIN_TOKEN_FILE` (a mounted Secret) or `BULLSHIP_ADMIN_TOKEN`; the server refuses to start without one, unless the database already has an active admin API key |
| Static API keys | Files | `BULLSHIP_KEYS`: one key per line with the path of its token file; the chart builds it from `staticKeys` |
| CLI | Subcommands of the binary | `version`, `healthcheck`, `backup`, `restore`; they work through `kubectl exec` on an image with no shell |
---

## 4. Solution Strategy

| Decision | Why |
|---|---|
| One Go binary embedding the SPA | Simplest possible self-hosting and distribution |
| SQLite as the only datastore | No external database to run; one file to back up |
| Whole dataset held in memory, SQLite as write-through copy | Evaluation never touches the disk; fits thousands of flags |
| Evaluation is a pure function of (flag state, context) | Easy to test, deterministic, reusable by SDKs *(planned)* |
| API-first; UI uses the same REST API | One contract for UI, scripts and SDKs |
| Flag values are arbitrary JSON | One mechanism for toggles, config values and variants |

---

## 5. Building Block View

### 5.1 Level 1: whole system
```
┌───────────────────────────── bullship (Go binary) ─────────────────────────────┐
│  HTTP mux ──▶ handlers ──▶ Store (in-memory map, RWMutex) ──▶ SQLite (WAL)     │
│                  │                                                             │
│                  └──▶ Flag.Evaluate (pure)                                     │
│  Embedded static files (web/dist) ◀── built from web/ (Svelte)                 │
└────────────────────────────────────────────────────────────────────────────────┘
```

### 5.2 Level 2: building blocks
| Block | Location | Responsibility |
|---|---|---|
| Entry point | `cmd/bullship/main.go` | `main()`: subcommands (`version`, `healthcheck`, `backup`, `restore`), JSON logs, Go memory limit from the cgroup, the build version |
| Config | `internal/config/` | `Config`, `FromEnv`: every `BULLSHIP_*` variable, checked at start |
| Database | `internal/database/db.go` | `Lock` (one server per file) and `Open`: pragmas, single connection, then the migrations |
| Migrations | `internal/database/migrate.go` | Append-only migrations through step 12; later steps add domain audit fields, durable jobs and before-state/request metadata |
| Backup and restore | `internal/database/backup.go` | `Backup` (`VACUUM INTO`), `StageRestore`, and `ApplyRestore` at the next start |
| Store | `internal/store/store.go` | In-memory definitions, environments, per-environment state and immutable `eval.Config` snapshots. Writers take `wmu` across the SQLite write; the `RWMutex` is held only for the in-memory swap, so reads never wait on the disk |
| Audit events | `internal/audit/`, `internal/store/audit.go` | Actor context, transactional event writes, event queries and shared audit/pipeline event storage |
| Scheduler | `internal/scheduler/` | One cancellable goroutine for durable one-shot jobs and registered periodic tasks; job handlers use the supplied transaction |
| Projects | `internal/store/projects.go` | `Project` and the Store methods `Projects`, `PutProject`, `DeleteProject` |
| Broker | `internal/store/broker.go` | `Broker`: wake-up channels per environment, the stream cap |
| Domain errors | `internal/store/errors.go` | `ErrInvalid`, `ErrNotFound`, `ErrConflict`, `ValidKey` |
| Auth & API keys | `internal/auth/` | `Auth`: in-memory hash lookup, `Authenticate`, database/static keys; `Authz`: users, OIDC, service accounts, roles, groups and project assignments |
| App and serve | `internal/server/server.go`, `serve.go` | `App` wires the database, Store and Auth; `Handler()` registers the routes and serves the embedded UI; `Serve` runs it with graceful shutdown on SIGTERM |
| Routes | `internal/server/flags.go`, `envs.go`, `projects.go`, `audit.go`, `changerequests.go` | Flag, environment, state, project, audit and change-request routes; audit listing and NDJSON export require `audit.read` |
| Insights | `internal/server/insights.go` | `Counters`, `ClientTracker`, count flush and rollup, `POST /api/metrics` and the insights routes |
| Signals and actions | `internal/server/signals.go` | Signal endpoints, stored payloads, action sets and runs, their routes, and `App.OnSignal` for later consumers of signals |
| Release templates | `internal/server/release_templates.go`, `internal/store/releaseplans.go` | Templates, release plans and their state machine; uses the scheduler job `release.advance`, `App.OnSignal` and `App.OnChangeRequest`. The Store ends plans in the transaction that deletes or moves a flag or deletes an environment. Not related to pipeline releases (`/api/releases`) |
| Experiments | `internal/store/experiments.go`, `internal/store/experiment_events.go`, `internal/server/experiments.go`, `internal/experiment` | Experiment states, the lock on the rules of a running experiment, the event ingest with running totals, the routes, and the statistics. Each batch of events is one transaction under the Store write lock. Totals change in that transaction, so results never scan the rows per user. `experiments.purge` runs every 10 minutes |
| Middleware and JSON helpers | `internal/server/middleware.go`, `respond.go` | `require` (key type and environment binding), CORS, `reply` (maps the errors to status codes), `decode` |
| Operations | `internal/server/ops.go` | Probes, the hand-written Prometheus endpoint, the access log |
| Live streams | `internal/server/stream.go` | `serveSSE`, `streamHandler` (flags stream) and `configStreamHandler` (config stream) |
| Embedded UI | `web/embed.go` | `web.Dist`: the built UI (`go:embed all:dist`) |
| Evaluation engine | `eval/` | `eval.Config`, `Flag`, `Rule`, `Condition` types and evaluation logic shared between server and SDKs |
| Go SDK | `sdk/go/` | Package `bullship` (`github.com/bullship-industries/bullship/sdk/go`): local evaluation via config stream and polling fallback; `metrics.go` reports evaluation counts and the client identity every minute; `experiments.go` queues exposures and tracked values (at most 10,000) and sends them every 10 s |
| TypeScript SDK | `sdk/js/` | Package `@bullship/sdk`: remote evaluation over the flags stream |
| Pipelines | `internal/pipeline/` | Pipeline definitions (immutable versions), the run engine (one goroutine per run), the block catalogue, plan and export |
| Kubernetes client | `internal/kube/` | Minimal `net/http` client for Jobs, pods and pod logs; in-cluster service account or `BULLSHIP_KUBE_API` |
| Pipeline routes | `internal/server/pipelines.go` | `/api/pipelines/...` routes (admin key), including `GET /api/pipelines/export` |
| Monitoring | `internal/monitor/`, `internal/server/monitor.go` | Prometheus range queries and pod parsing; `/api/monitor/...` routes (admin key) for the Monitoring page |
| Helm chart | `charts/bullship/` | StatefulSet with one replica and a PVC, Pod Security "restricted", optional Ingress, HTTPRoute, NetworkPolicy, ServiceMonitor; with `pipelines.enabled`, a Role and RoleBinding for Jobs per namespace and an optional Git export CronJob |
| Web UI | `web/src/` | Svelte 5 app: flag detail includes a paged audit timeline with JSON diffs; global Audit supports filtering, paging and NDJSON export; Change requests manages protection policies, approvals and scheduled apply; Insights shows flag usage, connected clients and stale flags; Signals manages endpoints and action sets and shows payloads and runs; Release templates manages templates, and the flag detail panel starts and controls a release |

### 5.3 Evaluation model
- A flag has `enabled`, a `default` (any JSON value) and an ordered list of `rules`; these live in the flag's state for one environment.
- A disabled flag returns `default` with reason `disabled`.
- Rules are checked in order; the first rule whose conditions all match (AND) wins, reason `rule:<index>`.
- Condition operators: `eq`, `neq`, `in`, `contains`, `gt`, `lt`. No match returns `default`, reason `default`.
- Not yet supported: regex and semver.

### 5.4 Data model
A flag is a global **definition** (`key`, `description`, `project`) plus one **state** per environment (`enabled`, `default`, `rules`). `Store` keeps `defs`, `projects`, `envs` and `state` maps under one `RWMutex`; `Store.Get(env, key)` merges definition and state into a `Flag`, so the evaluation engine is unaware of environments. Design spec: [milestone-1-flags-environments.md](milestone-1-flags-environments.md). Release templates are stored in `release_templates`, plans in `release_plans` (a snapshot of the milestones, the state before the release, the segment hashes and the flag state version the plan last wrote). API keys are stored in `api_keys` and mirrored in `Auth`; RBAC state is stored in roles, groups, memberships and assignments. Pipeline and domain audit events share the `events` table, with project/environment/flag metadata and actor type added by migration 7. Domain changes and their events commit atomically. Design specs: [pipelines](design/2026-12-06-pipelines-design.md) and [core milestones](design/2026-10-20-core-milestones-m2-m5-design.md).

Roadmap beyond Unleash OSS (features Unleash reserves for Enterprise: streaming, projects, dependencies, SSO, RBAC, change requests, analytics, signals, release templates): [design/2026-10-20-beyond-unleash-oss-design.md](design/2026-10-20-beyond-unleash-oss-design.md) *(proposed)*.

---

## 6. Runtime View

### 6.1 Evaluate a flag
1. Client sends `POST /api/environments/{env}/evaluate/{key}` with a JSON object context (empty body = empty context; a non-object gives 400).
2. Handler reads the merged flag (definition + state of `env`) from the in-memory Store under a read lock.
3. `Flag.Evaluate(ctx)` returns the value and a reason.
4. Response: `{"key", "value", "reason"}`. Unknown environment or flag gives 404.

`POST /api/environments/{env}/evaluate` does the same for all flags and returns `{key: value, ...}`, what an app client fetches on startup.

### 6.2 Change a flag
1. `PUT /api/environments/{env}/flags/{key}` with `{enabled, default, rules}` (omitted `default` becomes `false`, omitted `rules` becomes `[]`). Environment and flag must exist.
2. Store takes the write lock and upserts the state and its audit event in one SQLite transaction; **only after commit** does it update the in-memory map and publish to the broker.
3. Response returns the stored state.

Definitions (`PUT /api/flags/{key}`) and environments (`PUT /api/environments/{env}`) follow the same write order; redefining a flag or renaming an environment never touches state.

### 6.3 Startup
1. Read and check the configuration; a bad value stops the process with a message.
2. Take an exclusive lock on `<db>.lock`, so a second server on the same file refuses to start.
3. `database.ApplyRestore`: if `bullship restore` staged a file, swap it in; the old database stays as `<db>.before-restore`.
4. `database.Open`: open SQLite (WAL, `synchronous(FULL)`, `busy_timeout`, single connection), run pending migrations in one transaction (a database written by a newer binary is refused; an M1 database at `user_version` 0 is stamped as step 0 without re-running it).
5. `store.New` loads flag definitions, projects, environments and state into memory; the static keys from `BULLSHIP_KEYS` load into the key map.
6. The scheduler starts its single worker with the daily audit-retention purge, the count flush (every minute) and the count rollup (hourly).
7. The server listens. On SIGTERM it ends the streams, lets in-flight requests finish, stops the scheduler, writes the remaining evaluation counts and closes the database.

### 6.4 Live flag stream
1. Client connects to `GET /api/environments/{env}/stream` with the context as base64 JSON in the `Bullship-Context` header (the SDK; a URL ends up in proxy logs) or as `?context=<JSON object>` (`EventSource`). The header wins. A malformed or non-object context, or one over 8 KiB, gives 400. Above `BULLSHIP_MAX_STREAMS` open streams the server answers 503 with `Retry-After`.
2. The handler subscribes to the environment on the `Broker` **before** taking the first snapshot, so a change landing in between is not lost; an unknown environment gives 404.
3. It evaluates all flags from memory (read lock only, no SQLite) and sends `event: flags` / `data: {key: value, ...}`.
4. Every successful Store write publishes after the in-memory update: state writes signal their environment; flag definition writes and deletes signal all environments; deleting an environment closes its subscriptions, which ends those streams.
5. Signals are coalesced (channel buffer of 1, non-blocking send), so writers never wait on clients and a slow client gets the latest state rather than every intermediate one. On each signal the handler re-evaluates and sends one new `flags` event.
6. A `: ping` comment is sent every 25 s to keep proxies from closing idle connections; `X-Accel-Buffering: no` disables nginx buffering. Disconnecting cancels the subscription.

### 6.5 Authenticating a request
1. Token is extracted from `Authorization: Bearer <token>`, or `?key=<token>` on stream routes, which takes client keys only. Missing token gives 401 (`ErrUnauthorized`).
2. Hash token with SHA-256 and compare against the admin token's hash in constant time; on match, produce an admin principal.
3. Otherwise look up the hash in the in-memory active key map. Missing or revoked key gives 401. Active key updates `last_used_at` in memory.
4. Route middleware `Require(types...)`: admin keys pass everything; server/client keys must match allowed types and their bound environment (otherwise 403 `ErrForbidden`).
5. Principal is stored in the request context (`principalFrom`).

### 6.6 SDK config sync
1. Backend Go SDK connects to `GET /api/environments/{env}/config/stream` with a server key.
2. First snapshot arrives immediately as `event: config` with the full `eval.Config`, closing `Ready()`.
3. Subsequent changes to flags in the environment push a new `config` event, evaluated locally without network latency.
4. If the stream ends, the SDK keeps the last config and reconnects after a random wait (full jitter: 0 to 1 s, doubling to at most 30 s). An attempt that gets no config falls back to `GET .../config`. A stream that sends nothing for 50 s (two heartbeats) is replaced. The other SDKs read the flags stream and reconnect the same way, without the fallback. The wait starts again at 0 to 1 s only after a snapshot arrives, so a server that answers with an error, or ends a stream before the first snapshot, is asked less and less often.

### 6.7 Change request: create → review → apply
1. An administrator configures a change policy per (project, environment). When enabled, direct state writes return 409 `change request required`; clients create a request containing `set_state` or `clear_state` operations instead.
2. Creation snapshots each target `flag_env.version` (a missing state has version 0). A draft is submitted for review. Approval requires distinct users with `changerequest.approve`; the author cannot approve their own request, and an approval names the `revision` it reviewed, so an edit in between gives 409. A request created with an API key has no user as its author, so any user with the permission can approve it, including the one who holds the key. Reaching `required_approvals` moves it to `approved`; review can reject or cancel a request, and an approved request can be applied immediately or scheduled.
3. Apply checks every base version before writing. A mismatch marks the whole request `conflict`. Otherwise all changes run under one SQLite transaction and a savepoint. If any change fails, the savepoint rolls back every flag write and the request is marked `failed`; only after commit are in-memory states and streams updated.
4. Scheduled applies are durable `cr.apply` jobs on the shared scheduler; overdue jobs run when the scheduler starts. The scheduler uses its supplied transaction and runs registered after-commit callbacks only after a successful commit.
5. Every transition records an audit event. `OnChangeRequest` hooks run within the transaction for applied, rejected, cancelled, conflict and failed outcomes.
6. Protection also covers the indirect ways to change a protected state: a flag cannot leave a project that requires change requests anywhere, a flag with a state cannot move into one, and the conditions of a segment used there cannot change (all 409). A key deleted from such a project cannot be created in another one (`deleted_flags` remembers its project), and deleting a flag that is enabled or has a default other than `false` there needs a request. A request stores a hash of the conditions of every segment it uses; if one changes, approve and schedule answer 409 and apply ends in `conflict`. Raising `required_approvals` applies to requests that are already approved. An environment with an active policy, or an environment or project with open requests, cannot be deleted (409). Deleting a project deletes its closed requests; the audit events stay.

### 6.8 Evaluation counters
1. The evaluate routes call `Counters.Inc(env, flag, reason)`. A flag stream snapshot counts every flag it carries under the reason `stream`, because the server cannot see which flags the client reads; insights, sparklines and `last_evaluated` leave that reason out. Only server and client keys count, so a test in the Playground does not hide a stale flag. Deleting a flag or an environment deletes its counts. The Go SDK evaluates in its own process, adds up its counts and sends them to `POST /api/metrics` every minute and on `Close`; a failed report is kept and sent again.
2. Every 60 s `insights.flush` swaps each counter to zero and adds the counts to `eval_counts` (one row per hour, environment, flag and reason) in one transaction. If the write fails, the counts go back into the counters. `App.Close` flushes once more. A crash loses at most 60 s of counts.
3. Every hour `insights.rollup` moves raw hours older than 30 days into `eval_counts_daily` and deletes days older than 400 days, in one transaction, so a query over both tables never counts a row twice.
4. Insight queries read both tables. A range of up to 7 days inside the raw retention is hourly, anything else is daily, in UTC.
5. A stale flag is older than `stale_after_days` (default 30, 1 to 400) and is either `unused` (no evaluation in that time) or `constant` (only the reasons `default` and `disabled`, with the same default in every environment). A flag that open streams delivered in that time is never `unused`, and is `constant` only if no enabled environment has rules for it.

### 6.9 Signal to action
1. `POST /api/signals/{endpoint}` checks the bearer token against the stored SHA-256 hash in constant time, before it reads the body. An unknown endpoint, a wrong token and any other key give the same 401.
2. A body over 64 KiB or one that is not a JSON object gives 400 and is not stored. Otherwise the payload is stored, and only the newest 100 per endpoint are kept.
3. The payload is flattened to dot paths (`alerts.0.labels.service`). Each enabled action set of the endpoint whose conditions all match claims its cooldown with one `UPDATE`, so concurrent signals fire it once.
4. The actions run in order. Each one is authorized as the set's service account, then reads and writes the flag state under the Store write lock with the change request bypass. Only `enabled` changes, and a flag already in the target state is not written. A failed action does not stop the next ones.
5. The run (`ok` or `failed`) and an `action.run` audit event are written in one transaction. Then the `OnSignal` hooks get the payload, and the request answers 202.

### 6.10 Progressive release
1. `POST .../release` copies the milestones of the template into a plan, records the current flag state and writes milestone 1. One unfinished plan per flag and environment.
2. A milestone with `advance_after` gets a durable job `release.advance` with the reference `<plan>:<milestone>`. The handler ignores a job that no longer matches an active plan.
3. In a protected environment each milestone is a change request in review, also for timed steps. The author is the person who advanced, or for a timer the person who started the release, so that person cannot approve it. When the request is applied the plan is active again.
4. Before a write the plan compares the flag state version with the one it last wrote. Before it moves forward it also compares the segment hashes. On a difference a manual action gets 409, and a timer or safeguard pauses the plan with a reason.
5. A rollback writes the previous milestone, or at milestone 1 the state from before the release, with the change request bypass.
6. A matching safeguard signal pauses the plan or rolls it back.

| State | advance, timer | pause | resume | rollback | stop | signal | request applied | request ended otherwise |
|---|---|---|---|---|---|---|---|---|
| `active` | next milestone, or `completed` after the last | `paused` | 409 | `rolled_back` | `rolled_back`, no write | `paused` or `rolled_back` | | |
| `paused` | 409 (timer ignored) | 409 | `active` | `rolled_back` | `rolled_back`, no write | only a rollback safeguard acts | | |
| `awaiting_approval` | 409 (timer ignored) | 409 | 409 | 409 | 409 | remembered | `active`, or `paused` after a signal or an edit of the request | first milestone: `rolled_back`; later: `paused` at the previous one |
| `completed`, `rolled_back` | 409 (timer ignored) | 409 | 409 | 409 | 409 | ignored | | |

Deleting or moving the flag, or deleting the environment, ends the plan as `rolled_back` without writing flag state, and cancels its timer and its pending change request.

---

## 7. Deployment View

```
                    ┌──────────── StatefulSet, 1 replica ────────────┐
 UI / API  ──────▶  │ bullship  ──▶ /data/bullship.db (PVC, RWO)      │
 apps (SDK) ─SSE─▶  │ in-memory snapshot serves every read           │
                    └────────────────────────────────────────────────┘
 apps keep the last config in memory while the pod restarts
```

| Aspect | Today |
|---|---|
| Artifact | Image `ghcr.io/bullship-industries/bullship` (distroless `static:nonroot`, user 65532, linux/amd64 and linux/arm64) and chart `oci://ghcr.io/bullship-industries/charts/bullship`. `make build` builds the UI and the binary for local use |
| Runtime | One pod, one SQLite file (+ WAL files) on a PVC at `/data`; read-only root filesystem, no capabilities |
| Config | `BULLSHIP_*` environment variables (README), including `BULLSHIP_TRUSTED_PROXIES`; secrets arrive as files from Secrets |
| Scaling | Vertical only; one pod owns the database. The chart has no replica count |
| Backup | `bullship backup` through `kubectl exec`, or Litestream as a sidecar ([operations.md](operations.md)) |
| Release | A `v*` tag runs `.github/workflows/release.yml`: two-platform image with SBOM and provenance attestations, chart pushed as an OCI artifact, both signed with keyless cosign |
| CI | `.github/workflows/ci.yml` on each pull request: gofmt, vet, race tests, govulncheck, UI check, SDK tests, chart lint and kubeconform, the kind end-to-end test, DCO sign-off |

TBD: TLS termination guidance (the chart leaves it to the Ingress or Gateway).

---

## 8. Crosscutting Concepts

| Concept | Current approach |
|---|---|
| Persistence | SQLite; tables `flags` (definition), `projects`, `environments`, `flag_env` (per-environment state); rules stored as JSON text. `projects(key, name, description)` and `flags.project` (`NOT NULL DEFAULT 'default'`). Schema changes are appended steps of `migrations` (`migrate.go`); `PRAGMA user_version` records how many ran. Step 0 creates the M1 tables and seeds `production` once (while `environments` is empty), copying pre-environment flag state into it; step 1 adds projects; step 2 adds `api_keys` (`id`, `name`, `type`, `env`, `projects`, `prefix`, `hash` unique, `created_at`, `last_used_at`, `revoked_at`). Step 3 adds the pipeline tables: immutable pipeline versions, runs and step state, and `events`. Run and step state is in SQLite, so after a restart the engine resumes runs and re-attaches to Jobs by name. Legacy `flags.enabled/def/rules` columns stay but are never read after the seed |
| Concurrency | Many readers, writes serialised: writer mutex `wmu` across the SQLite write, `RWMutex` only for the in-memory swap, single DB connection; one scheduler goroutine runs periodic tasks and durable jobs |
| Change requests | Policies and requests are stored in `cr_settings` and `change_requests`; each flag state has a version used for stale-change detection. Protected writes return 409 unless the operation uses the narrow `withCRBypass` path (change-request apply, B9 actions and release rollback). Versions never repeat: `flag_env_versions` keeps the last version of a deleted state, so a recreated one continues from it; requests are limited to 100 changes and non-user authors use id 0 |
| Signals | Endpoint tokens (`bs_sig_` and 32 random bytes) are stored hashed and shown once. `POST /api/signals/{endpoint}` authenticates with that token only, outside `require`. The management routes need the `admin` root role or an admin key. Events written by an action have `actor_type` `action` and the set key as actor |
| Releases | A plan write, the flag state or change request, the timer job and the audit event share one transaction. Audit types are `release.started`, `advanced`, `paused`, `resumed`, `completed` and `rolled_back`; events from a safeguard have `actor_type` `safeguard`. A template edit does not change a running plan. A signal endpoint that an unfinished plan uses cannot be deleted |
| Analytics | Lock-free counters: no Store lock and no disk access on the evaluate path. Connected clients are in memory only and dropped after 24 h without a request |
| Durability | WAL with `synchronous(FULL)`: an acknowledged write survives a power loss of the node |
| Error handling | Sentinel errors (`ErrInvalid`, `ErrNotFound`, `ErrConflict`) wrapped with detail; `reply` maps them to 400/404/409, everything else to 500, as plain text |
| Security | Bearer tokens for API keys (`bs_<type>_<26 base32>`); only SHA-256 hash is stored. Management routes use server-side RBAC; server/client keys remain environment- and project-scoped. Pipeline, release overview, monitoring, signal and release template management needs the `admin` root role or an admin key; a service account is held to its root role like a user. On the SDK routes a service account gets only the flags of projects it can see, and an open stream follows changes to project visibility and access. `?key=` only on stream routes and only for client keys. Static keys come from Secret files and cannot be revoked in the UI. CORS allow-list via `BULLSHIP_CORS_ORIGINS`. Request bodies capped at 1 MiB, request headers at 32 KiB, stream context at 8 KiB, open streams at `BULLSHIP_MAX_STREAMS`. The admin token is never generated or logged. `X-Forwarded-For` is honored only from peers in `BULLSHIP_TRUSTED_PROXIES`, walking right-to-left to select the first untrusted hop. Every response carries a Content-Security-Policy (scripts from the server only, no framing), `X-Content-Type-Options`, `X-Frame-Options` and `Referrer-Policy`; API answers are `no-store`. Domain changes record actor, before-state and after-state in the same transaction, excluding credentials and hashes. |
| Logging | `log/slog` JSON on stdout; one access-log line per request (probes excluded) |
| Observability | `/livez`, `/readyz`; Prometheus text on `BULLSHIP_METRICS_ADDR`: `bullship_build_info`, `bullship_http_requests_total`, `bullship_stream_clients`, `bullship_stream_clients_max` |
| Configuration | Environment variables only, checked at start; `_FILE` variant for the admin token |
| Testing | Plain `testing`; table-driven tests for evaluation (`eval_test.go`); store and API tests use `helpers_test.go` (`newTestApp`, `do`, `put`) against a temp-dir SQLite and `httptest` |
| Simplifications | Listed in section 11 with the limit and the way to lift it; older ones are still marked in code with `ponytail:` comments |
| UI | Svelte 5 runes; generic table renderer; static assets embedded |

Audit events include `{id, at, actor_type, actor_id, actor_name, ip, user_agent, type, project, env, flag, target, before, data}`. `data` contains the public after-state or JSON `null` for deletes; `before` contains the prior state for updates, deletes and revocations. Both exclude credentials and password/token hashes. Pipeline events retain their existing fields in the same table. `audit_retention_days` defaults to 365; zero disables purging. Audit list queries are cursor-paged newest-first; NDJSON export reads bounded ascending batches and closes each result set before writing to the client.

---

## 9. Architecture Decisions

Lightweight ADR log. Add a row (or split into `docs/adr/`) when a decision is made.

| # | Decision | Status | Rationale |
|---|---|---|---|
| 1 | Go + Svelte + SQLite stack | Accepted | Single binary, easy self-hosting, no external services |
| 2 | Pure-Go SQLite driver (`modernc.org/sqlite`) | Accepted | No CGO, simple cross-builds |
| 3 | Whole dataset in memory, SQLite write-through | Accepted | Fast reads; ceiling of thousands of flags |
| 4 | Flag values are arbitrary JSON | Accepted | Covers toggles, config and variants uniformly |
| 5 | Flag definitions global, state per environment | Accepted | Same flag, independent rollout per environment |
| 6 | Environment in the URL path | Accepted | Explicit, cache-friendly, easy for SDKs |
| 7 | Licence: Apache-2.0 for server, chart and SDKs | Accepted | Companies that ban AGPL can adopt it, and a chart meant to be embedded in other charts lives on adoption |
| 8 | OpenFeature compatibility for SDKs | Open | TBD |
| 9 | Sentinel errors map to HTTP status in one place (`reply`) | Accepted | `ErrInvalid`/`ErrNotFound`/`ErrConflict` give 400/404/409, anything else 500; handlers stay thin |
| 10 | Schema changes via ordered migrations + `PRAGMA user_version` | Accepted | All pending steps run in one transaction at startup; a database newer than the binary is refused; existing steps are never edited |
| 11 | Flag keys stay globally unique; project is a column on the definition (evaluate routes are project-free) | Accepted | Evaluation and SDK routes keep their shape; moving a flag is a `PUT` with another `project` |
| 12 | Shared `eval` package with immutable `eval.Config` snapshots | Accepted | Server evaluation, config distribution and Go SDK evaluate through identical code and produce identical results |
| 13 | In-memory SHA-256 hash lookup for active API keys | Accepted | Evaluate and stream paths never touch disk for authentication |
| 14 | TypeScript SDK uses standard `fetch` with ReadableStream rather than `EventSource` | Accepted | Runs uniformly in browser and Node 20+ environments without third-party EventSource polyfills |
| 15 | Go SDK lives in same Go module (`sdk/go`) initially | Accepted | Simplifies mono-repo development during early milestones; ADR 8 (OpenFeature) remains open. The module path is `github.com/bullship-industries/bullship` |
| 16 | One replica, on purpose; a StatefulSet, not a Deployment | Accepted | SQLite has one writer and each process keeps its own copy in memory. A StatefulSet never runs two pods with one identity, and its PVC survives `helm uninstall` |
| 17 | Keep SQLite on Kubernetes | Accepted | A PVC with `ReadWriteOnce`, `synchronous(FULL)` and a file lock are enough for one pod; an external database would break "one binary, one file" |
| 18 | Reliability comes from the clients, not from server replicas | Accepted | SDKs keep the last flags, reconnect with jittered backoff, and applications gate readiness on the first config. An outage means "no changes", never "wrong values" |
| 19 | Evaluation never waits on disk | Accepted | A separate writer mutex holds SQLite writes; the read lock covers only the in-memory swap |
| 20 | Secrets arrive as files; the chart never generates one | Accepted | A file does not show in `/proc/<pid>/environ`; `auth.existingSecret` keeps the token out of Helm values and history |
| 21 | Standard library only for operations | Accepted | `log/slog`, `signal.NotifyContext`, `http.ResponseController`, a hand-written Prometheus endpoint: no new dependency |
| 22 | Migrations run at start, no Helm hook Jobs | Accepted | One pod and one transaction per start; a hook would need the volume the pod holds |
| 23 | Backup and restore are subcommands; restore is staged and applied at the next start | Accepted | The image has no shell, and the server holds the data in memory, so the file cannot change under it |
| 24 | API keys can come from Secrets (`staticKeys`) | Accepted | An application chart and Bullship share one Secret, so an install needs no click in the UI |
| 25 | The stream context travels in the `Bullship-Context` header | Accepted | A URL, with the user attributes in it, ends up in proxy and ingress logs |
| 26 | A container step is a Kubernetes Job (D4) | Accepted | Steps need isolation and any tool image. A Job gives both, and Kubernetes already runs it. Runners outside Kubernetes are out of scope |
| 27 | The Kubernetes API is called with `net/http` and the service account token; no `client-go` (D5) | Accepted | Same reason as ADR 1 and 21: no large dependency for four calls. The chart grants Roles per namespace, never cluster-wide rights |
| 28 | A pipeline version is immutable; saving creates version N+1 (D7) | Accepted | A run and a subflow block name a version, so a running pipeline never changes under it |
| 29 | One engine goroutine per run; step state is in SQLite (D9) | Accepted | One replica (ADR 16). After a restart the engine resumes runs and re-attaches to Jobs by name |
| 30 | Domain audit events commit atomically with the change | Accepted | A failed event insert rolls back the mutation; pipeline and domain events share the `events` table |
| 31 | One shared durable scheduler | Accepted | A single cancellable worker runs one-shot jobs and periodic tasks; transactional handlers let later milestones share scheduling semantics |
| 32 | Audit export uses keyset batches | Accepted | The SQLite pool has one connection; bounded reads close before response writes so slow clients do not block writers |
| 33 | Change request apply is all-or-nothing with state versions | Accepted | Capture versions at request creation and validate all targets before applying; a savepoint rolls back partial writes |
| 34 | In-memory state changes happen after the transaction commits | Accepted | Scheduled handlers use the supplied transaction and scheduler after-commit callbacks, so failed jobs cannot publish uncommitted state |
| 35 | Scheduled jobs hold the Store write lock through their after-commit callbacks | Accepted | Commits and in-memory swaps happen in the same order, so a concurrent write cannot leave stale state in memory |
| 36 | Counters are a `sync.Map` of atomics, drained by swapping each to zero; entries are never deleted | Accepted | Deleting an entry could lose the count of a concurrent increment that already holds it |
| 37 | Connected clients are tracked in memory only | Accepted | The list is a live view; storing it would add writes for no lasting value |
| 38 | Action sets bypass change requests | Accepted | A kill switch cannot wait for an approval. Only an admin can create a set, and every run is audited |
| 39 | The cooldown is claimed with one `UPDATE` in SQLite | Accepted | The claim is atomic for concurrent signals and survives a restart |
| 40 | Later features consume signals through `App.OnSignal` | Accepted | Release safeguards (B10) need the payload, not a second inbound route |
| 41 | Release plans are rows plus a durable job, not in-memory timers | Accepted | A timed step survives a restart |
| 42 | Safeguards are signal-driven; Bullship computes no metrics | Accepted | Thresholds belong to the alerting system |
| 43 | A release rollback bypasses change requests | Accepted | An emergency stop cannot wait for an approval. It only restores a state that was live, and only if nobody changed the flag since |
| 44 | A release never overwrites a change made outside it | Accepted | A kill switch or a manual edit must survive a later timer. Stop ends the plan without a write |
| 45 | The rules of a running experiment are locked, also for approved change requests | Accepted | A changed rule, value or segment mixes users between variants and makes the result wrong. Disabling the flag, changing its default and raising the rollout percent stay possible |
| 46 | An experiment stores an HMAC of the user id with a random salt per experiment | Accepted | No raw user id on disk, and ids cannot be joined across experiments. The salt is deleted with the rows per user, 90 days after the stop |

---

## 10. Quality Requirements

### 10.1 Quality tree
- **Operability**: single binary, single file, minimal config
- **Performance**: evaluation from memory
- **Correctness**: deterministic evaluation, tested
- **Security**: authenticated writes, scoped API keys

### 10.2 Quality scenarios
| ID | Scenario | Target |
|---|---|---|
| Q1 | Operator installs and runs a new instance | One binary, no dependencies, running in minutes |
| Q2 | App evaluates a flag | No disk access on the read path; latency target TBD |
| Q3 | Kill switch flipped | New value served on the next evaluation request; connected stream clients receive the new value in the next event; no polling |
| Q4 | Concurrent reads during a write | Reads never see a partially written flag |
| Q5 | Instance restarts | All flag state restored from SQLite |

Targets marked TBD need load testing once SDKs exist.

---

## 11. Risks and Technical Debt

| Item | Type | Detail / mitigation |
|---|---|---|
| Open write API | Resolved (M2) | All `/api/` endpoints require API keys; server/client keys scoped to environments/projects |
| Dataset must fit in RAM | Debt | Fine for thousands of flags; add paging/LRU if needed |
| Single instance, single writer | Risk | No HA by design (ADR 16, 18). Writes stop while the pod restarts; SDKs keep their flags. Litestream gives continuous backup ([operations.md](operations.md)) |
| Audit event table grows over time | Risk | B6 adds configurable retention and NDJSON export; operators should set a suitable retention period and export records they must keep |
| UI on mock data | Debt | Replaced page by page as milestones land |
| MVP scope very broad | Risk | Order milestones, define out-of-scope list (see PRD open questions) |
| Problem validation | Risk | PRD evidence is an assumption so far |
| Step images pinned by tag | Debt | Step images use tags, not digests (`internal/kube/spec.go`). Pin digests once releases are signed |
| Rootless BuildKit and seccomp/AppArmor | Debt | The `build` block runs rootless BuildKit. It needs relaxed seccomp/AppArmor on clusters that enforce them. The Job keeps `RuntimeDefault`. Relax the policy for that Job outside Bullship |
| Hand-written YAML export | Debt | The YAML export is a hand-written emitter for one fixed shape (`internal/server/pipelines.go`). Use a YAML library if the shape grows |
| Step log in SQLite | Debt | The step log is a TEXT column capped at 1 MiB, counted in characters. The tail is kept. Move logs to files or object storage if they grow |
| Releases and segments | Debt | A segment edit changes the live milestone at once, as for any rule. The plan only refuses to move forward. A rollback in a protected environment is refused when a segment of the restored state changed, because that would publish targeting nobody approved. A rollback safeguard then pauses the release. Elsewhere a rollback does not check segments |
| Safeguard during approval | Debt | A signal while a change request is pending is only remembered: the request can still be applied, and the plan then pauses without a rollback |
| Safeguard delivery | Debt | A safeguard that fails with an internal error is logged and not retried. A timer that fails with an internal error leaves the plan `active` without a timer |
| Release timers and their starter | Debt | Timed steps continue when the person who started the release loses the permission or is disabled |
| Release history | Debt | The newest 20 plans per flag and environment are kept, and only the latest is shown. The audit log keeps the rest |
| Release templates in the UI | Debt | The UI creates percentage milestones that serve `true`, and safeguards without filters. Other rules and filters need the API. A template is edited through the API |
| Run stream reloads whole run | Debt | The run stream reloads the whole run from SQLite on each change. This is fine for admin use. Add per-step deltas if many viewers watch one run |
| Audit across projects | Debt | `audit.read` is global: its holder also sees the events of private projects, in the list and in the export. Give it only to people who may see everything |
| Evaluation counts | Debt | A crash loses up to 60 s of counts. Past 200,000 distinct counters, new reasons are counted as `other`. The server cannot see which streamed flags a client reads, so while streams are in use an unread flag is not reported as `unused` |
| Connected clients | Debt | Capped at 10,000 clients, 1000 instances per client and 100,000 instances in total. An open stream counts as one request, when it connects, and stays in the list while it is open |
| Constant flags | Debt | A default that changed inside the window is not detected |
| Shared stream cap | Debt | Run streams share the `BULLSHIP_MAX_STREAMS` cap with SDK streams |
| Action runs | Debt | Runs are never pruned (only deleted with their set); the API lists the newest 100 |
| Signal flattening | Debt | A JSON key that contains a dot can give the same path as a nested value; which one a filter sees is then not defined |
| Signal delivery | Debt | No rate limit, and each request, also a rejected one, reads SQLite. Actions run inside the request. A failed action is not retried, still uses the cooldown, and the answer is 202, so the sender does not retry. A crash during the actions can lose the run record |
| Signal endpoint tokens | Debt | A token cannot be rotated: delete the action sets and the endpoint, then create them again |
| References from action sets | Debt | Deleting a service account, flag, environment or project does not check action sets; their next run fails and records why |

---

## 12. Glossary

| Term | Meaning |
|---|---|
| Flag | Named, remotely controlled value (boolean, string, number or JSON object) |
| Environment | Isolated set of flag state, e.g. production, staging; created and deleted through the API, at least one always exists |
| Flag definition | Global part of a flag: key, description and project; one per flag |
| Project | Named group of flags (`key`, `name`, `description`); `default` always exists and cannot be deleted; a project with flags cannot be deleted |
| Migration step | One element of the ordered `migrations` list in `internal/database/migrate.go`; `PRAGMA user_version` counts the applied steps |
| Audit event | A timestamped domain or pipeline change with actor/request metadata; domain writes store before/after state in the same transaction |
| Audit retention | The configured number of days audit and login events are kept; zero means keep forever |
| Actor | The authenticated API key, user or service account responsible for a change; startup work is `system` |
| Change request | A reviewable set of environment-scoped flag changes, approved by distinct users before apply |
| Protected environment | A (project, environment) whose direct flag-state writes require a change request |
| Bypass | Internal context allowing a narrowly scoped operation to write protected state; used by CR apply and B9 actions |
| Scheduler job | A durable one-shot task in SQLite, run by the shared scheduler when its due time arrives |
| Connected client | A distinct API key, `X-Bullship-App` and `User-Agent` seen in the last 24 hours |
| Stale flag | A flag nobody evaluated (`unused`) or that only returned one default everywhere (`constant`) for `stale_after_days` |
| Reason counter | The number of evaluations per environment, flag and evaluation reason |
| Signal endpoint | A named inbound URL with its own token that receives JSON from another system |
| Action set | Filters on a signal payload plus an ordered list of flag actions, run as a service account with a cooldown |
| Action run | The recorded result of one execution of an action set |
| Release template | A named, ordered list of milestones |
| Release plan | One run of a template on a flag in one environment, with its own copy of the milestones |
| Milestone | A set of rules that a release writes, with an optional `advance_after` |
| Safeguard | A signal endpoint and filters that pause or roll back a release |
| Trusted proxy | A peer in `BULLSHIP_TRUSTED_PROXIES` whose forwarded client chain may be used for request metadata |
| Flag state | Per-environment part of a flag: `enabled`, `default`, `rules`; a flag without stored state in an environment is disabled with default `false` |
| Rule | Ordered list of conditions (AND) plus the value returned when all match |
| Condition | Test on a context attribute using an operator (`eq`, `in`, ...) |
| Context | JSON object describing the caller (user id, country, plan, ...) |
| Segment | Reusable named group of conditions *(planned)* |
| Kill switch | Flag used to disable a feature instantly |
| Progressive rollout | Releasing a feature to a growing share of users *(planned)* |
| Evaluation reason | Why a value was chosen: `disabled`, `default`, `rule:<n>` |
| SDK | Client library that fetches and evaluates flags; Go (local evaluation) and TypeScript (remote evaluation) exist, others *(planned)* |
| API key | Bearer token of type `admin`, `server` or `client`; `server`/`client` keys are bound to an environment and projects; only the SHA-256 hash is stored |
