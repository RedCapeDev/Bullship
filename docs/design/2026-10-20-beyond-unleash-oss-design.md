# Beyond Unleash OSS: roadmap design

> **Status: PROPOSED.** Roadmap of features Bullship ships for free that Unleash only offers in its paid Enterprise tier.
> Architecture: [arc42.md](../arc42.md). Prerequisite milestone: [milestone-1-flags-environments.md](../milestone-1-flags-environments.md).
> Gap source: [Unleash OSS and Enterprise comparison](https://docs.getunleash.io/support/oss-comparison) (read 2026-10-20).

## 1. Intent

arc42 quality goal 2 says Bullship is "fully open source: no enterprise tier, no artificial limits on projects or users". This document lists what that means in practice. Every capability that Unleash marks ❌ or *limited* in OSS either gets a Bullship milestone below or is listed as a non-goal with a reason. Everything ships in the single binary, using one SQLite file.

## 2. Goals, non-goals, anti-goals

**Goals**
- Close every Unleash OSS gap that a self-hosted team of up to around 200 engineers actually feels: environments, projects, governance, identity, audit, analytics, automation and release safety.
- Keep the deployment story unchanged: one binary, one SQLite file, no external services.

**Non-goals** (each comes with the alternative a user can use)
| Unleash Enterprise item | Why not | Alternative |
|---|---|---|
| SAML SSO | Large XML/crypto surface | OIDC only; bridge SAML IdPs through Keycloak or Dex |
| SCIM provisioning | Rarely needed at the target size | OIDC auto-provisioning plus group-claim mapping (B4/B5) |
| Banners | Little value | - |
| Managed cloud, multi-region Edge, HA | Conflicts with "one binary, one file" | Litestream for off-site replication *(doc only)* |
| IP allow-lists, access logs | Better done at the reverse proxy | Proxy config documented in deployment guide |

**Anti-goals** (we have failed if any of these happen, even when the feature works)
- A feature that needs Redis, Postgres, a proxy or any other extra process.
- A licence check, a "pro" build or a feature gated by configuration flags that exist only to upsell.
- Per-seat, per-project or per-environment limits.
- Evaluation that touches disk or waits on a writer for longer than the in-memory map update.

## 3. Gap matrix

| Unleash OSS | Unleash Enterprise | Bullship | Milestone |
|---|---|---|---|
| 2 environments | Unlimited | Unlimited | M1 (already designed) |
| 1 project | Unlimited | Unlimited | B2 |
| ❌ Real-time streaming (Edge) | ✅ | SSE built into the binary | B1 |
| ❌ Flag dependencies | ✅ | ✅ | B3 |
| ❌ Naming patterns, link templates | ✅ | ✅ | B3 |
| ❌ SSO | ✅ | OIDC | B4 |
| ❌ Service accounts | ✅ | ✅ | B4 |
| ❌ Login history | ✅ | ✅ | B4 |
| Basic roles | Project/custom roles, groups | ✅ | B5 |
| ❌ Private/protected projects | ✅ | ✅ | B5 |
| Basic audit log | IP data, 2-year retention | IP data, configurable retention (no cap) | B6 |
| ❌ Event timeline | ✅ | ✅ | B6 |
| ❌ Change requests | ✅ | ✅ plus scheduled changes | B7 |
| ❌ Analytics, network view | ✅ | Evaluation analytics, connected clients, stale flags | B8 |
| ❌ Signals and actions | ✅ | ✅ | B9 |
| ❌ Release templates, safeguarded progression | ✅ | ✅ | B10 |

## 4. Global constraints

- Go backend, no CGO, `modernc.org/sqlite`, Svelte 5 UI embedded with `go:embed` (arc42 §2).
- Every feature is in every build. No licence code paths.
- Read path: evaluate endpoints take at most the Store `RLock` and never do SQLite I/O. Analytics counters on the read path are lock-free (atomics).
- New Go dependencies are limited to `golang.org/x/crypto` (password hashing), `golang.org/x/oauth2` and `github.com/coreos/go-oidc/v3` (OIDC, B4). Any other dependency needs a new arc42 ADR row.
- Every new key (project, role, group, signal endpoint, template) matches `^[a-z0-9._-]{1,64}$`, the same rule as M1.
- Schema changes go through the migration runner introduced in B2. No more `CREATE TABLE IF NOT EXISTS` for new tables.
- Write order stays the same as today: SQLite first, then update the in-memory state only after the write succeeds.
- Every milestone updates the relevant arc42 sections in the same change. Known ceilings are marked with `ponytail:` comments.

## 5. Order and dependencies

M1–M5 are the existing milestones (M2 auth + API keys + SDKs, M3 segments, M4 audit log, M5 percentage rollouts/A-B). The B-milestones are inserted where their prerequisites exist.

```mermaid
graph LR
  M1[M1 flags+envs] --> B1[B1 live stream]
  M1 --> B2[B2 projects + migrations]
  M2 --> B3[B3 deps, naming, links]
  B2 --> M2[M2 auth, API keys, SDKs]
  M2 --> B4[B4 identity: OIDC, service accounts, login history]
  B4 --> B5[B5 RBAC, groups, private projects]
  M2 --> M3[M3 segments]
  M2 --> M4[M4 audit log]
  M4 --> B6[B6 advanced audit + timeline]
  B5 --> B7[B7 change requests + schedules]
  B6 --> B7
  B2 --> B3
  M2 --> B8[B8 analytics + network view]
  B5 --> B9[B9 signals + actions]
  B6 --> B9
  M5[M5 rollouts / A-B] --> B10[B10 release templates + safeguards]
  B9 --> B10
```

Build sequence: M1 → B1 → B2 → M2 → B3 → B4 → B5 → M3 → M4 → B6 → B7 → B8 → B9 → M5 → B10. B3 comes after M2 because dependencies are evaluated inside the shared `eval.Config` that M2 introduces.

Step-level plans for every milestone, together with the cross-milestone interface contract, are listed in [2026-10-20-milestones-index.md](../plans/2026-10-20-milestones-index.md). M2–M5 are specified in [2026-10-20-core-milestones-m2-m5-design.md](2026-10-20-core-milestones-m2-m5-design.md).

## 6. Milestones

### B1: Live flag stream (SSE)
**Status: IMPLEMENTED** (`stream.go`).

Unleash OSS has no streaming; it needs Enterprise Edge. Bullship streams from the binary itself.
- `GET /api/environments/{env}/stream?context=<url-encoded JSON object>` responds with `text/event-stream`.
- Right after connecting, the server sends `event: flags` whose `data` is the evaluate-all map `{key: value}` for that context. It sends another `flags` event after every change that affects the environment.
- Bursts of changes are coalesced: a slow client gets the latest state, not every intermediate one. Writers never block on readers.
- A `: ping` comment is sent every 25 s. Headers: `Cache-Control: no-cache`, `X-Accel-Buffering: no`.
- If the environment is deleted, the stream ends. Unknown env gives 404. A context that is not a JSON object gives 400.
- No auth until M2. M2 puts the API-key check on this route like every other evaluate route.

### B2: Projects and migration runner
> **Status: IMPLEMENTED.**

Unleash OSS allows 1 project.
- Migration runner `migrate.go`: an ordered list of `func(*sql.Tx) error`. `PRAGMA user_version` records the applied count. All pending steps run in one transaction at startup. Step 0 is the existing M1 schema plus seed, so old databases upgrade cleanly.
- `projects(key PK, name, description)`. Project `default` is seeded and cannot be deleted. Deleting a project that still has flags gives 409.
- `flags.project` column, `NOT NULL DEFAULT 'default'`. Flag keys stay globally unique, so evaluation routes keep their shape.
- API: `GET/PUT/DELETE /api/projects[/{project}]`. `PUT /api/flags/{key}` accepts `project` (defaults to `default`; an unknown project gives 404). `GET /api/flags?project=` filters the list.
- UI: Projects page, plus a project filter on Flags.

### B3: Flag dependencies, naming patterns, link templates
- **Dependencies** are stored on the global flag definition: `requires: [{flag, values?}]`. They are evaluated in the same environment and context as the child.
  - The requirement is met if the parent's reason is not `disabled` and, when `values` is set, the parent's value is JSON-equal to one of them. When `values` is omitted, the parent's value must also not be `false`.
  - If a requirement is not met, the child returns its own `default` with reason `dependency:<parent>`.
  - Only one level is allowed: a parent cannot itself have `requires`, and a flag that is a parent cannot gain `requires` (400). This rules out cycles.
  - The parent must be in the same project. Deleting a parent that still has children gives 409. If the parent has no state in the environment, it counts as disabled.
  - `Flag.Evaluate` stays pure. The dependency check wraps it.
- **Naming pattern** per project: `{pattern (RE2), example, description}`. It applies to *new* flag keys only. A mismatch gives 400, and the error message includes the example.
- **Links**: each project has `link_templates: [{title, url}]` with placeholders `{{flag}}` and `{{project}}`. Each flag has its own `links: [{title, url}]`. `GET /api/flags` returns the merged list. URLs must be `http`/`https`.

### B4: Identity (after M2)

> **Status: IMPLEMENTED** (B4).
B4 adds whatever M2 does not already ship for human users.
- `users(id, email UNIQUE, name, password_hash NULL, disabled, created_at)` and `sessions(token_hash, user_id, expires_at, ip, user_agent)` with an HttpOnly, SameSite=Lax cookie. Passwords are hashed with bcrypt.
- First admin: set by `BULLSHIP_ADMIN_EMAIL` + `BULLSHIP_ADMIN_PASSWORD`. If those are unset on an empty users table, the server logs a one-time setup URL at startup.
- **OIDC**: configured with `BULLSHIP_OIDC_ISSUER`, `_CLIENT_ID`, `_CLIENT_SECRET`, `_REDIRECT_URL`. Users are auto-provisioned on first login with the default root role (setting, default `viewer`). Login uses the authorization-code flow with PKCE and verifies `state` and `nonce`.
- **Service accounts**: principals that are not people. Each has a role and one or more admin tokens (shown once, stored hashed), used for CI/Terraform. They are separate from M2's SDK keys.
- **Login history**: `login_events(at, email, user_id NULL, method password|oidc, ok, reason, ip, user_agent)`. `GET /api/admin/login-history` lists them. They are purged by the audit retention setting (B6).

### B5: RBAC, groups, private projects
- Fixed permission enum: `flag.create`, `flag.update`, `flag.delete`, `state.write` (scoped to an env list), `project.manage`, `env.manage`, `segment.manage`, `apikey.manage`, `user.manage`, `changerequest.approve` (scoped to an env list), `audit.read`.
- Built-in root roles: `admin` (everything), `editor` (all flag/state/segment permissions in open projects), `viewer` (read only). **Custom roles** are named permission sets, of type `root` or `project`.
- **Groups** have members. An optional OIDC claim value maps to a group, and membership syncs at each login.
- **Project assignments** are tuples (principal = user | group | service account, project role, project).
- **Project visibility**:
  - `open` (default): everyone reads, root role governs writes.
  - `protected`: everyone reads, only members write.
  - `private`: only members see the project; it is hidden from lists, and other users get 404.
- One authorizer, `authorize(principal, permission, project, env) error`. Every mutating handler calls it, and the decision is computed from an in-memory copy of roles and assignments.

### B6: Advanced audit log and event timeline (extends M4) *(implemented)*
- Each event records `id, at, actor_type (user|service_account|api_key|system|action), actor_id, ip, user_agent, type, project, env, flag, before JSON, after JSON`.
- The client IP comes from `X-Forwarded-For` only when the peer address is in `BULLSHIP_TRUSTED_PROXIES` (a CIDR list). Otherwise it is the remote address.
- Retention setting `audit_retention_days`: default 365, `0` = keep forever. A purge runs once a day.
- **Timeline**: `GET /api/events?flag=&env=&project=&actor=&from=&to=&cursor=` (paged). The UI shows a per-flag timeline with a before/after JSON diff, and a global feed.
- Export: `GET /api/events/export?from=&to=` streams NDJSON.

### B7: Change requests and scheduled changes
> **Status: IMPLEMENTED.**

- Each (project, env) has a setting `{enabled, required_approvals ≥ 1}`. The UI exposes a policy control for each project/environment pair.
- When enabled, direct state writes to that env return 409 `change request required`. A global `DELETE /api/flags/{key}` returns 409 while the flag has state with `enabled=true` in any env that requires change requests. The way to remove it is a request that clears that state first.
- `POST /api/change-requests {project, env, title, changes: [{op: set_state|clear_state, flag, payload}]}`. Requests are env-scoped only. `clear_state` deletes the `flag_env` row, so the flag reads as disabled there, and never touches other envs. Each change records the target's `version` at creation (new integer column on `flag_env`, incremented on every write; a missing row counts as version 0).
- Lifecycle: `draft → in_review → approved → applied`, with side exits `rejected` and `cancelled`. Approvals come from distinct users holding `changerequest.approve` for that env. The author cannot approve their own request. Any edit after an approval resets approvals.
- Apply runs in one SQLite transaction. If any `version` moved, the whole request is marked `conflict` and nothing is applied.
- **Scheduled**: an approved request can carry `scheduled_at`. It is applied by the shared scheduler (`scheduler.go`, introduced in B6 with a durable `jobs(id, kind, ref, due_at, state, error)` table) under job kind `cr.apply`. A failed scheduled apply ends in state `failed`, with the reason recorded in the audit event.

### B8: Analytics and network view (after M2)
**Status: IMPLEMENTED.**
- Server-side evaluations increment atomic counters per (env, flag, reason). The `reason` set is bounded by the rule count. Every 60 s the counter map is swapped for a fresh one and the old map is flushed to `eval_counts(hour, env, flag, reason, count)` (upsert-add) in one transaction. Flushing never holds the Store lock. A crash loses at most 60 s of counts. Raw hours are kept 30 days, daily rollups kept 400 days.
- **Connected clients**: per API key + `X-Bullship-App` header + SDK `User-Agent`, the server tracks last seen, requests per hour and distinct instance ids (`X-Bullship-Instance`). Instance ids are capped at 1000 per client (`ponytail:`). These are kept in memory only and are not persisted.
- **Stale flags**: flags not evaluated in any env for `stale_after_days` (setting, default 30), and flags that have returned one constant value everywhere for that long.
- API: `GET /api/insights/flags/{key}?from=&to=`, `GET /api/insights/sparklines?days=`, `GET /api/insights/clients`, `GET /api/insights/stale`. The UI adds an Insights page and sparklines on Flags.

### B9: Signals and actions (after B5, B6)
**Status: IMPLEMENTED.**
- A **signal endpoint** is a named inbound URL, `POST /api/signals/{endpoint}`, authenticated with its own bearer token (stored hashed). It accepts a JSON body of at most 64 KiB, and the last 100 payloads per endpoint are kept.
- An **action set** has:
  - a trigger: an endpoint plus filters, which are M1 `Condition`s evaluated against the payload flattened to dot-paths;
  - actions: an ordered list of `enable_flag|disable_flag {project, env, flag}`;
  - an actor: a service account whose permissions are enforced;
  - a cooldown in seconds.
- Typical use: an Alertmanager webhook flips a kill switch.
- Action sets bypass change requests, because only an `admin` can create one *(design call)*. Every execution writes an audit event with `actor_type=action`.

### B10: Release templates and safeguarded progression (after M5, B9)
**Status: IMPLEMENTED.**
- A **template** is a named, ordered list of milestones. Each milestone is a list of M5 rollout rules (for example 1% → 10% → 50% → 100%) with an optional `advance_after` duration.
- Applying a template to (flag, env) creates a release plan whose `current` milestone writes that milestone's rules as the env state. This goes through B7 if change requests are enabled for that env.
- Progression: `POST .../release/advance` moves forward manually; otherwise the scheduler advances after `advance_after`.
- **Safeguards**: a release plan names B9 signal endpoints plus filters. When one fires, progression pauses, and the plan can optionally roll back to the previous milestone. Bullship does not compute metrics itself; thresholds live in the alerting system that sends the signal *(design call)*.

## 7. Calls made in this document (review these)
1. OIDC only, no SAML or SCIM.
2. Flag keys stay globally unique across projects, so evaluation URLs don't change.
3. Dependencies are one level deep, same project, stored globally rather than per env (Unleash does the same).
4. B9 action sets bypass change requests.
5. B10 safeguards are signal-driven, with no metrics engine inside Bullship.
6. B1 goes in before auth. The stream is as open as every other M1 route until M2.
7. The M1 plan referenced by arc42 (`.claude/plans/bullship.plan.md`) is not in this checkout (`.claude` is git-ignored). A replacement M1 plan is listed in the milestones index and follows the M1 design spec unchanged.
8. Locking: flag data stays under the Store `RWMutex`. Users, roles, groups and assignments live in a separate `Authz` struct with its own `RWMutex`, so logins and role edits never block evaluation. B5 visibility applies to the management API only. SDK evaluation access is governed by M2 API keys (scoped to projects after B2), not by user visibility.
9. Dependency evaluation happens on demand inside `eval.Config.Evaluate` (M2 package). The config holds every flag of the env, so the parent is looked up there and evaluated with the same context. Evaluate-all memoises parent results within the call. Validation (one level, same project, delete guard) is done in memory under the Store write lock, not with SQLite foreign keys.
10. Change requests are env-scoped: `clear_state` replaces any notion of a global delete inside a request (see B7).
11. A single durable scheduler is introduced in B6, where the first need is the retention purge. It provides a `jobs` table for one-shot jobs plus non-durable periodic tasks. B7 (`cr.apply`), B8 (flush/rollup) and B10 (`release.advance`) reuse it rather than adding one ad-hoc timer per feature.
