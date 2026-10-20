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
| Management + evaluation API | HTTP/JSON under `/api/` | No authentication yet *(planned: API keys)* |
| Web UI | Static files served from `/` | Embedded in the binary (`go:embed web/dist`) |
| Storage | Local SQLite file | Path from `BULLSHIP_DB` (default `bullship.db`) |
| Listen address | TCP | From `BULLSHIP_ADDR` (default `:8080`) |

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
| HTTP layer | `main.go` | Routing (`net/http` mux), JSON in/out, body size limit (1 MiB), serving the UI |
| Store | `main.go` | In-memory flag map guarded by `sync.RWMutex`; write-through to SQLite; loads everything at start |
| Evaluation engine | `eval.go` | `Flag`, `Rule`, `Condition` types and `Flag.Evaluate(ctx)`; returns value and reason |
| Web UI | `web/src/` | Svelte 5 app: menu with sections, tables, playground; currently on mock data (`mock.ts`) |

### 5.3 Evaluation model (current)
- A flag has `enabled`, a `default` (any JSON value) and an ordered list of `rules`.
- A disabled flag returns `default` with reason `disabled`.
- Rules are checked in order; the first rule whose conditions all match (AND) wins, reason `rule:<index>`.
- Condition operators: `eq`, `neq`, `in`, `contains`, `gt`, `lt`. No match returns `default`, reason `default`.
- Not yet supported: percentage rollouts, regex, semver, segments *(planned)*.

### 5.4 Planned structure *(milestone 1)*
Flag definitions become global; flag state (enabled, default, rules) becomes per environment. Design spec: [milestone-1-flags-environments.md](milestone-1-flags-environments.md); plan: `.claude/plans/bullship.plan.md`. Further blocks to add: audit log, segments, API keys/auth, SDKs.

Roadmap beyond Unleash OSS (features Unleash reserves for Enterprise: streaming, projects, dependencies, SSO, RBAC, change requests, analytics, signals, release templates): [superpowers/specs/2026-10-20-beyond-unleash-oss-design.md](superpowers/specs/2026-10-20-beyond-unleash-oss-design.md) *(proposed)*.

---

## 6. Runtime View

### 6.1 Evaluate a flag
1. Client sends `POST /api/evaluate/{key}` with a JSON context (empty body = empty context).
2. Handler reads the flag from the in-memory Store under a read lock.
3. `Flag.Evaluate(ctx)` returns the value and a reason.
4. Response: `{"key", "value", "reason"}`. Unknown flag gives 404.

`POST /api/evaluate` does the same for all flags and returns `{key: value, ...}` — what an app client fetches on startup.

### 6.2 Change a flag
1. `PUT /api/flags/{key}` with the flag body.
2. Store takes the write lock, upserts into SQLite, and **only on success** updates the in-memory map.
3. Response returns the stored flag.

### 6.3 Startup
Open SQLite (WAL, `busy_timeout`, single connection), create the schema if missing, load all flags into memory, start listening.

---

## 7. Deployment View

| Aspect | Today |
|---|---|
| Artifact | One executable with the UI embedded; the UI must be built first (`cd web && npm run build`) because `web/dist` is embedded |
| Runtime | One process, one SQLite file (+ WAL files) |
| Config | Environment variables `BULLSHIP_DB`, `BULLSHIP_ADDR` |
| Scaling | Vertical only; a single instance owns the database |
| Backup | Copy the SQLite file (use SQLite backup / checkpoint for consistency) |

TBD: container image, release pipeline, TLS termination guidance, high availability.

---

## 8. Crosscutting Concepts

| Concept | Current approach |
|---|---|
| Persistence | SQLite, rules stored as JSON text; schema created with `CREATE TABLE IF NOT EXISTS`; no migration framework yet *(planned with milestone 1)* |
| Concurrency | Many readers, writes serialised: `RWMutex` plus a single DB connection |
| Error handling | Handlers return plain-text HTTP errors (400 bad body, 404 unknown flag, 500 storage error) |
| Security | None yet: no authentication, writes are open. Request bodies capped at 1 MiB. *(planned: API keys, auth)* |
| Logging | Standard `log` package; startup message only |
| Testing | Plain `testing`; table-driven tests for evaluation (`eval_test.go`) |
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
| 5 | Flag definitions global, state per environment | Proposed (milestone 1 plan) | Same flag, independent rollout per environment |
| 6 | Environment in the URL path | Proposed | Explicit, cache-friendly, easy for SDKs |
| 7 | Licence | Open | Permissive vs copyleft TBD |
| 8 | OpenFeature compatibility for SDKs | Open | TBD |

---

## 10. Quality Requirements

### 10.1 Quality tree
- **Operability**: single binary, single file, minimal config
- **Performance**: evaluation from memory
- **Correctness**: deterministic evaluation, tested
- **Security** *(planned)*: authenticated writes, scoped API keys

### 10.2 Quality scenarios
| ID | Scenario | Target |
|---|---|---|
| Q1 | Operator installs and runs a new instance | One binary, no dependencies, running in minutes |
| Q2 | App evaluates a flag | No disk access on the read path; latency target TBD |
| Q3 | Kill switch flipped | New value served on the next evaluation request; propagation to SDK caches TBD |
| Q4 | Concurrent reads during a write | Reads never see a partially written flag |
| Q5 | Instance restarts | All flag state restored from SQLite |

Targets marked TBD need load testing once SDKs exist.

---

## 11. Risks and Technical Debt

| Item | Type | Detail / mitigation |
|---|---|---|
| Open write API | Risk (high) | No auth yet; run only on trusted networks until API keys land |
| Dataset must fit in RAM | Debt | Fine for thousands of flags; add paging/LRU if needed |
| Single instance, single writer | Risk | No HA; revisit if demanded (e.g. replication, litestream) |
| No migration mechanism | Debt | Add before the second schema change ships to users |
| UI on mock data | Debt | Replaced page by page as milestones land |
| MVP scope very broad | Risk | Order milestones, define out-of-scope list (see PRD open questions) |
| Problem validation | Risk | PRD evidence is an assumption so far |

---

## 12. Glossary

| Term | Meaning |
|---|---|
| Flag | Named, remotely controlled value (boolean, string, number or JSON object) |
| Environment | Isolated set of flag state, e.g. production, staging *(planned)* |
| Rule | Ordered list of conditions (AND) plus the value returned when all match |
| Condition | Test on a context attribute using an operator (`eq`, `in`, ...) |
| Context | JSON object describing the caller (user id, country, plan, ...) |
| Segment | Reusable named group of conditions *(planned)* |
| Kill switch | Flag used to disable a feature instantly |
| Progressive rollout | Releasing a feature to a growing share of users *(planned)* |
| Evaluation reason | Why a value was chosen: `disabled`, `default`, `rule:<n>` |
| SDK | Client library that fetches and evaluates flags *(planned)* |
