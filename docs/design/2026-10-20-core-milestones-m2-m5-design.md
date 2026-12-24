# Core milestones M2–M5: design spec

> **Status: PROPOSED.** This document covers milestones M2–M5, which arc42 names but no spec describes yet. The PRD (`.claude/prds/bullship.prd.md`) is not in this checkout, so every decision below is a design call. Each one is marked so it can be reviewed.
> Related: [arc42](../arc42.md), [M1 spec](../milestone-1-flags-environments.md), [roadmap beyond Unleash OSS](2026-10-20-beyond-unleash-oss-design.md).
> Code-level names for every milestone: [milestones index](../plans/2026-10-20-milestones-index.md).

## M2: Authentication, API keys, SDKs
> **M2 status: IMPLEMENTED**


**Goal.** Writes stop being open, and applications get official SDKs.

**API keys.**

| Type | Can call | Env-bound | Notes |
|---|---|---|---|
| `admin` | everything | no | management API + UI |
| `server` | evaluate, stream, config, config stream, metrics (B8) | yes | backend SDKs; local evaluation |
| `client` | evaluate, stream | yes | browser/mobile; public by nature; CORS-enabled |

- Token format is `bs_<type>_<26 chars base32>`. Only the SHA-256 is stored, and the full token is shown once at creation. Lookup uses an in-memory map keyed by hash, so the evaluate path makes no disk read.
- Keys can carry `projects` (default `["*"]`). Evaluate, config and stream return only flags in those projects.
- `last_used_at` is updated in memory and flushed every 60 s *(call)*.
- Header `Authorization: Bearer <token>`. EventSource cannot set headers, so stream routes also accept `?key=<token>` *(call)*.
- A server or client key used on another env's path gets 403. A missing or unknown token gets 401.
- **Bootstrap.** `BULLSHIP_ADMIN_TOKEN`, when set, is an admin credential that is never stored. If it is unset and no admin key exists, the server creates one at startup and logs it once.
- **CORS.** `BULLSHIP_CORS_ORIGINS` is a comma list. Matching origins get CORS headers on evaluate and stream routes, and `OPTIONS` preflight is answered.

**Shared evaluation package.** `eval.go` moves to package `github.com/bullship/bullship/eval`. A new `eval.Config` holds one environment's flags (and, later, segments) and has `Evaluate`/`EvaluateAll` methods. The server evaluates through `eval.Config` and the Go SDK evaluates through the same code, so results always match *(call)*.

**New routes.**
- `GET /api/environments/{env}/config` (server): the env's `eval.Config` as JSON.
- `GET /api/environments/{env}/config/stream` (server): SSE `event: config` with the full config, once on connect and again on every change.
- `GET|POST /api/api-keys` and `DELETE /api/api-keys/{id}` (revoke).

**SDKs** *(call: Go + TypeScript first; OpenFeature providers later, arc42 ADR 8 stays open)*.
- **Go**, `sdk/go`, package `bullship`, same Go module:
  - Uses a server key and evaluates locally from the config.
  - Takes live updates from the config stream. If the stream drops, it falls back to polling every 30 s.
  - API: `New`, `Bool`, `Value`, `Close`.
  - Until the first config arrives, it returns the caller's default with reason `not_ready`.
- **TypeScript**, `sdk/js`, npm package `@bullship/sdk`, ES module for browser and Node 20+:
  - Uses a client key and remote evaluation: it subscribes to `/stream?key=&context=` and keeps the evaluated map.
  - API: `new BullshipClient({url, key, env, context})`, `ready()`, `isEnabled(key)`, `getValue(key, fallback)`, `setContext(ctx)` (reconnects), `on('change', fn)`, `close()`.

**UI.** A login screen asks for an admin token and keeps it in `localStorage`. Every request sends the token. The API keys page is live: create (token shown once), list, revoke.

**Out of scope.** Users and SSO (B4), roles (B5), OpenFeature, SDKs other than Go and TS.

## M3: Segments

> **Status: IMPLEMENTED** (M3).

**Goal.** Reusable targeting groups, plus rule editing in the UI.

- A segment is `{key, name, description, project?, conditions[]}`. A segment with `project` set can be used only by flags in that project. Without it, the segment is global.
- `eval.Rule` gains `segments: [key,...]`. A rule matches when all of its own conditions and all conditions of every referenced segment match (AND).
- Segments travel inside `eval.Config`, so SDKs evaluate them locally.
- Writing a rule that references an unknown or out-of-project segment returns 400. Deleting a segment that is still in use returns 409 with the usage list.
- Routes: `GET /api/segments`, `PUT|DELETE /api/segments/{key}`, `GET /api/segments/{key}/usage` → `[{flag, env, rule}]`.
- **UI.**
  - The Segments page is live, with a condition editor.
  - A flag detail view gets a per-env rule editor (conditions, segments, value). M1 deferred this to M3.
  - The Playground is live: pick env and flag, edit the context, and see the value and reason.

## M4: Audit log (basic)

**Status: IMPLEMENTED.**

**Goal.** Every change is recorded with who made it and when.

- An event is `{id, at, actor_type, actor_id, actor_name, type, project, env, flag, data}`. `data` is the stored object after the change, or `null` for deletes.
- Events are written in the **same SQLite transaction** as the change, so neither can exist without the other.
- The actor comes from the request principal. Startup tasks and migrations record as `system`.
- Event types (`<object>.<verb>`):
  - flags: `flag.created`, `flag.updated`, `flag.deleted`
  - state: `state.updated`
  - environments: `env.created`, `env.updated`, `env.deleted`
  - projects: `project.created`, `project.updated`, `project.deleted`
  - segments: `segment.created`, `segment.updated`, `segment.deleted`
  - API keys: `apikey.created`, `apikey.revoked`
- Identity and RBAC: `user.*`, `service_account.*`, `role.*`, `group.*`, `access.updated`, `setting.updated`
- Pipeline events keep their existing fields in the same event table.
- `GET /api/events?limit=50&before=<id>` requires `audit.read` and returns newest first.
- UI: a new "Audit log" page under Admin.
- Kept forever. Retention arrives in B6.

## M5: Percentage rollouts and A/B variants

> **Status: IMPLEMENTED.**

**Goal.** Release to a growing share of users, and split traffic between values.

- `eval.Rule` gains `rollout: {percent, stickiness}`:
  - `percent` is 0–100 with at most 2 decimals.
  - `stickiness` is a context attribute and defaults to `userId`.
  - The rule matches only if its conditions and segments match **and** `bucket(flagKey, stickinessValue) < percent × 100`, with buckets 0–9999.
  - A missing stickiness attribute means no match *(call: deterministic, not random)*.
- `eval.Rule` gains `variants: [{value, weight}]`:
  - Weights are integers that sum to 1000.
  - When the rule matches, the variant is chosen by `bucket(flagKey + ":variant", stickinessValue)` over 1000 buckets.
  - The reason becomes `rule:<n>:variant:<i>`, and the variant's value replaces the rule's `value`.
- Bucketing: 32-bit FNV-1a of `seed + ":" + value`, mixed with the MurmurHash3 `fmix32` finalizer, modulo the bucket count. Without the finalizer, the assignments of different flags are correlated. Number context values are formatted with `strconv.FormatFloat(v, 'f', -1, 64)` and booleans as `true`/`false`. It is the same function in server and Go SDK.
- Validation on write returns 400 when:
  - `percent` is out of range;
  - variant weights do not sum to 1000;
  - `variants` is non-empty while `value` is set.
- UI: a rollout slider and a variants table in the rule editor. The Playground shows the chosen variant.
- B8 counts reasons per evaluation, so variant exposure counts come for free there.
