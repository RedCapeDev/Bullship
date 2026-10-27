# Bullship — Architecture Documentation (arc42)

> Living document. Sections describe what **exists today** unless marked *(planned)*. Update a section in the same change that alters it. `TBD` means not decided yet — do not invent content.

Requirements source: [`.claude/prds/bullship.prd.md`](../.claude/prds/bullship.prd.md). Implementation plans: `.claude/plans/`.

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
| SQLite driver | `modernc.org/sqlite` — pure Go, no CGO, easy cross-compilation |
| Licensing | Fully open source; licence TBD (permissive vs copyleft) |
| Deployment | Single self-hosted binary with the UI embedded |
| Budget / team | Small project, minimal dependencies preferred |

Convention: simplifications with a known ceiling are marked in code with a `ponytail:` comment naming the limit and the upgrade path.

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
| Live flag stream | SSE: `GET /api/environments/{env}/stream?context=<JSON>` (also accepts `?key=<token>`) | `event: flags` with the evaluated map on connect and after each change; `: ping` every 25 s; server/client keys |
| Web UI | Static files served from `/` | Embedded in the binary (`go:embed web/dist`); login with admin token |
| CORS | HTTP preflight (`OPTIONS`) & headers | Configured via `BULLSHIP_CORS_ORIGINS`; evaluate and stream routes only |
| Storage | Local SQLite file | Path from `BULLSHIP_DB` (default `bullship.db`) |
| Bootstrap / listen | TCP | `BULLSHIP_ADDR` (default `:8080`); bootstrap admin token from `BULLSHIP_ADMIN_TOKEN` or generated at startup |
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

### 5.1 Level 1 — whole system
```
┌───────────────────────────── bullship (Go binary) ─────────────────────────────┐
│  HTTP mux ──▶ handlers ──▶ Store (in-memory map, RWMutex) ──▶ SQLite (WAL)     │
│                  │                                                             │
│                  └──▶ Flag.Evaluate (pure)                                     │
│  Embedded static files (web/dist) ◀── built from web/ (Svelte)                 │
└────────────────────────────────────────────────────────────────────────────────┘
```

### 5.2 Level 2 — building blocks
| Block | Location | Responsibility |
|---|---|---|
| Entry point | `main.go` | `main()`: read config, build the `App`, listen |
| Config | `config.go` | `Config`, `configFromEnv` (`BULLSHIP_DB`, `BULLSHIP_ADDR`, `BULLSHIP_ADMIN_TOKEN`, `BULLSHIP_CORS_ORIGINS`) |
| App | `app.go` | `App` wires DB, Store and Auth; `Handler()` registers routes and serves the embedded UI; `Close()` |
| Database | `db.go` | `openDB`: pragmas, single connection, then `migrate` |
| Migrations | `migrate.go` | `migrations` (step 0 = M1 schema + seed, step 1 = projects, step 2 = api_keys), `runMigrations` (`PRAGMA user_version`) |
| Projects | `projects.go` | `Project`, Store methods (`Projects`, `PutProject`, `DeleteProject`) and `/api/projects` routes |
| Errors and JSON helpers | `errors.go` | Sentinel errors (`ErrInvalid`, `ErrNotFound`, `ErrConflict`, `ErrUnauthorized`, `ErrForbidden`), `reply`, `decode`, `validKey` |
| Store | `store.go` | In-memory definitions, environments, per-environment state and immutable `eval.Config` snapshots under `sync.RWMutex`; write-through to SQLite |
| Flag and state routes | `api_flags.go`, `api_envs.go` | Flag definition, environment, per-environment state, evaluate and config routes |
| Auth & API keys | `auth.go`, `apikeys.go` | `Auth`, in-memory hash lookup, `Require` middleware, bootstrap admin key, CORS middleware |
| Live streams | `stream.go` | `Broker` (wake-up channels), `serveSSE`, `streamHandler` (flags stream) and `configStreamHandler` (config stream) |
| Evaluation engine | `eval/` | `eval.Config`, `Flag`, `Rule`, `Condition` types and evaluation logic shared between server and SDKs |
| Go SDK | `sdk/go/` | Package `bullship`: local evaluation via config stream and polling fallback |
| TypeScript SDK | `sdk/js/` | Package `@bullship/sdk`: remote evaluation over the flags stream |
| Web UI | `web/src/` | Svelte 5 app: Flags, Projects, Environments and API keys pages are live; Login with admin token; Settings and Segments on mock data (`web/src/mock.ts`) |

### 5.3 Evaluation model
- A flag has `enabled`, a `default` (any JSON value) and an ordered list of `rules`; these live in the flag's state for one environment.
- A disabled flag returns `default` with reason `disabled`.
- Rules are checked in order; the first rule whose conditions all match (AND) wins, reason `rule:<index>`.
- Condition operators: `eq`, `neq`, `in`, `contains`, `gt`, `lt`. No match returns `default`, reason `default`.
- Not yet supported: percentage rollouts, regex, semver, segments *(planned)*.

### 5.4 Data model
A flag is a global **definition** (`key`, `description`, `project`) plus one **state** per environment (`enabled`, `default`, `rules`). `Store` keeps `defs`, `projects`, `envs` and `state` maps under one `RWMutex`; `Store.Get(env, key)` merges definition and state into a `Flag`, so the evaluation engine is unaware of environments. Design spec: [milestone-1-flags-environments.md](milestone-1-flags-environments.md). API keys are stored in `api_keys` and mirrored in `Auth` (see 5.2). Further blocks to add: audit log, segments.

Roadmap beyond Unleash OSS (features Unleash reserves for Enterprise: streaming, projects, dependencies, SSO, RBAC, change requests, analytics, signals, release templates): [superpowers/specs/2026-10-20-beyond-unleash-oss-design.md](superpowers/specs/2026-10-20-beyond-unleash-oss-design.md) *(proposed)*.

---

## 6. Runtime View

### 6.1 Evaluate a flag
1. Client sends `POST /api/environments/{env}/evaluate/{key}` with a JSON object context (empty body = empty context; a non-object gives 400).
2. Handler reads the merged flag (definition + state of `env`) from the in-memory Store under a read lock.
3. `Flag.Evaluate(ctx)` returns the value and a reason.
4. Response: `{"key", "value", "reason"}`. Unknown environment or flag gives 404.

`POST /api/environments/{env}/evaluate` does the same for all flags and returns `{key: value, ...}` — what an app client fetches on startup.

### 6.2 Change a flag
1. `PUT /api/environments/{env}/flags/{key}` with `{enabled, default, rules}` (omitted `default` becomes `false`, omitted `rules` becomes `[]`). Environment and flag must exist.
2. Store takes the write lock, upserts into SQLite in a transaction, and **only on success** updates the in-memory map (SQLite first, memory second).
3. Response returns the stored state.

Definitions (`PUT /api/flags/{key}`) and environments (`PUT /api/environments/{env}`) follow the same write order; redefining a flag or renaming an environment never touches state.

### 6.3 Startup
`openDB`: open SQLite (WAL, `busy_timeout`, single connection), run pending migrations in one transaction (a database written by a newer binary is refused; an M1 database at `user_version` 0 is stamped as step 0 without re-running it). `newStore` loads flag definitions, projects, environments and state into memory, then the server starts listening.

### 6.4 Live flag stream
1. Client connects to `GET /api/environments/{env}/stream?context=<JSON object>`. A malformed or non-object context gives 400.
2. The handler subscribes to the environment on the `Broker` **before** taking the first snapshot, so a change landing in between is not lost; an unknown environment gives 404.
3. It evaluates all flags from memory (read lock only, no SQLite) and sends `event: flags` / `data: {key: value, ...}`.
4. Every successful Store write publishes after the in-memory update: state writes signal their environment; flag definition writes and deletes signal all environments; deleting an environment closes its subscriptions, which ends those streams.
5. Signals are coalesced (channel buffer of 1, non-blocking send), so writers never wait on clients and a slow client gets the latest state rather than every intermediate one. On each signal the handler re-evaluates and sends one new `flags` event.
6. A `: ping` comment is sent every 25 s to keep proxies from closing idle connections; `X-Accel-Buffering: no` disables nginx buffering. Disconnecting cancels the subscription.

### 6.5 Authenticating a request
1. Token is extracted from `Authorization: Bearer <token>`, or `?key=<token>` for stream routes only. Missing token gives 401 (`ErrUnauthorized`).
2. Hash token with SHA-256. If `BULLSHIP_ADMIN_TOKEN` is set, compare against its hash in constant time; on match, produce an admin principal.
3. Otherwise look up the hash in the in-memory active key map. Missing or revoked key gives 401. Active key updates `last_used_at` in memory.
4. Route middleware `Require(types...)`: admin keys pass everything; server/client keys must match allowed types and their bound environment (otherwise 403 `ErrForbidden`).
5. Principal is stored in the request context (`principalFrom`).

### 6.6 SDK config sync
1. Backend Go SDK connects to `GET /api/environments/{env}/config/stream` with a server key.
2. First snapshot arrives immediately as `event: config` with the full `eval.Config`, closing `Ready()`.
3. Subsequent changes to flags in the environment push a new `config` event, evaluated locally without network latency.
4. If the stream disconnects, the SDK falls back to polling `GET .../config` every 30 s while attempting to re-establish the stream.

---

## 7. Deployment View

| Aspect | Today |
|---|---|
| Artifact | One executable with the UI embedded; the UI must be built first (`cd web && npm run build`) because `web/dist` is embedded |
| Runtime | One process, one SQLite file (+ WAL files) |
| Config | Environment variables `BULLSHIP_DB`, `BULLSHIP_ADDR`, `BULLSHIP_ADMIN_TOKEN`, `BULLSHIP_CORS_ORIGINS` |
| Scaling | Vertical only; a single instance owns the database |
| Backup | Copy the SQLite file (use SQLite backup / checkpoint for consistency) |

TBD: container image, release pipeline, TLS termination guidance, high availability.

---

## 8. Crosscutting Concepts

| Concept | Current approach |
|---|---|
| Persistence | SQLite; tables `flags` (definition), `projects`, `environments`, `flag_env` (per-environment state); rules stored as JSON text. `projects(key, name, description)` and `flags.project` (`NOT NULL DEFAULT 'default'`). Schema changes are appended steps of `migrations` (`migrate.go`); `PRAGMA user_version` records how many ran. Step 0 creates the M1 tables and seeds `production` once (while `environments` is empty), copying pre-environment flag state into it; step 1 adds projects; step 2 adds `api_keys` (`id`, `name`, `type`, `env`, `projects`, `prefix`, `hash` unique, `created_at`, `last_used_at`, `revoked_at`). Legacy `flags.enabled/def/rules` columns stay but are never read after the seed |
| Concurrency | Many readers, writes serialised: `RWMutex` plus a single DB connection |
| Error handling | Sentinel errors (`ErrInvalid`, `ErrNotFound`, `ErrConflict`) wrapped with detail; `reply` maps them to 400/404/409, everything else to 500, as plain text |
| Security | Bearer tokens for API keys (`bs_<type>_<26 base32>`); only SHA-256 hash is stored. Management routes require admin key; server/client keys are environment- and project-scoped. `?key=` only on stream routes. CORS allow-list via `BULLSHIP_CORS_ORIGINS`. Request bodies capped at 1 MiB. |
| Logging | Standard `log` package; startup message only |
| Testing | Plain `testing`; table-driven tests for evaluation (`eval_test.go`); store and API tests use `helpers_test.go` (`newTestApp`, `do`, `put`) against a temp-dir SQLite and `httptest` |
| Simplifications | Marked in code with `ponytail:` comments (ceiling plus upgrade path) |
| UI | Svelte 5 runes; generic table renderer; static assets embedded |

TBD: configuration management, observability (metrics/health), API versioning, audit event format.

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
| 7 | Licence | Open | Permissive vs copyleft TBD |
| 8 | OpenFeature compatibility for SDKs | Open | TBD |
| 9 | Sentinel errors map to HTTP status in one place (`reply`) | Accepted | `ErrInvalid`/`ErrNotFound`/`ErrConflict` give 400/404/409, anything else 500; handlers stay thin |
| 10 | Schema changes via ordered migrations + `PRAGMA user_version` | Accepted | All pending steps run in one transaction at startup; a database newer than the binary is refused; existing steps are never edited |
| 11 | Flag keys stay globally unique; project is a column on the definition (evaluate routes are project-free) | Accepted | Evaluation and SDK routes keep their shape; moving a flag is a `PUT` with another `project` |
| 12 | Shared `eval` package with immutable `eval.Config` snapshots | Accepted | Server evaluation, config distribution and Go SDK evaluate through identical code and produce identical results |
| 13 | In-memory SHA-256 hash lookup for active API keys | Accepted | Evaluate and stream paths never touch disk for authentication |
| 14 | TypeScript SDK uses standard `fetch` with ReadableStream rather than `EventSource` | Accepted | Runs uniformly in browser and Node 20+ environments without third-party EventSource polyfills |
| 15 | Go SDK lives in same Go module (`sdk/go`) initially | Accepted | Simplifies mono-repo development during early milestones; ADR 8 (OpenFeature) remains open |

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
| Single instance, single writer | Risk | No HA; revisit if demanded (e.g. replication, litestream) |
| UI on mock data | Debt | Replaced page by page as milestones land |
| MVP scope very broad | Risk | Order milestones, define out-of-scope list (see PRD open questions) |
| Problem validation | Risk | PRD evidence is an assumption so far |

---

## 12. Glossary

| Term | Meaning |
|---|---|
| Flag | Named, remotely controlled value (boolean, string, number or JSON object) |
| Environment | Isolated set of flag state, e.g. production, staging; created and deleted through the API, at least one always exists |
| Flag definition | Global part of a flag: key, description and project; one per flag |
| Project | Named group of flags (`key`, `name`, `description`); `default` always exists and cannot be deleted; a project with flags cannot be deleted |
| Migration step | One element of the ordered `migrations` list in `migrate.go`; `PRAGMA user_version` counts the applied steps |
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
