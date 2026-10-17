# Milestone 1 — Flags & Environments (design spec)

> **Status: PLANNED — not implemented.** This document describes the target design from `.claude/plans/bullship.plan.md` (approved). Update it to "implemented" facts as the code lands. Architecture overview: [arc42.md](arc42.md).

## 1. Goal
A team can create a flag once and toggle it independently per environment (e.g. `production`, `staging`).

## 2. Current state (baseline)
- One flat `flags` table: `key`, `description`, `enabled`, `def`, `rules` (`main.go`).
- A flag carries a single `enabled`, default and rule list, shared by everyone.
- Routes: `GET/PUT/DELETE /api/flags[/{key}]`, `POST /api/evaluate[/{key}]`.
- `Flag.Evaluate(ctx)` in `eval.go` is a pure function and **does not change** in this milestone.
- UI pages Flags and Environments run on mock data (`web/src/mock.ts`).

## 3. Target model

| Concept | Scope | Fields |
|---|---|---|
| Flag definition | Global | `key`, `description` |
| Flag state | Per (environment, flag) | `enabled`, `default` (any JSON), `rules` |
| Environment | Global | `key`, `name` |

A flag with no stored state in an environment behaves as: `enabled=false`, `default=false`, `rules=[]` (so it evaluates to `false` with reason `disabled`).

`Store.Get(env, key)` returns a merged `Flag` (definition + that environment's state), so `Flag.Evaluate` is reused unchanged.

## 4. Storage

```sql
-- existing; description stays, enabled/def/rules columns are no longer read
flags(key PK, description, enabled, def, rules)

environments(key PK, name)                                   -- WITHOUT ROWID
flag_env(flag_key, env_key, enabled, def, rules,
         PRIMARY KEY (flag_key, env_key))                    -- WITHOUT ROWID
```
`rules` stays JSON text, as today.

### Seed and migration (one-shot, in one transaction)
Runs at startup only when `environments` is empty:
1. Insert environment `production`.
2. Copy every existing `flags` row into `flag_env` for `production` (`enabled`, `def`, `rules`).

A fresh database therefore starts with one `production` environment and no flags. No migration framework yet (see arc42 section 11); add one before the next schema change.

### Invariants
- At least one environment always exists (deleting the last one is rejected).
- Deleting an environment deletes its `flag_env` rows; deleting a flag deletes its `flag_env` rows.
- State can only be written for an existing flag **and** existing environment.
- Write order: SQLite first, in-memory map only after success (as today).

## 5. API (planned)

Keys (`flag`, `env`) must match `^[a-z0-9._-]{1,64}$` (400 otherwise). Unknown env or flag gives 404. Bodies are capped at 1 MiB. No authentication in this milestone.

| Method and path | Purpose | Body | Response |
|---|---|---|---|
| `GET /api/flags` | List flags with state in every environment | — | `[{key, description, environments: {env: State}}]` |
| `PUT /api/flags/{key}` | Create/update a definition | `{description}` | `{key, description}` |
| `DELETE /api/flags/{key}` | Delete flag and all its state | — | `{ok: true}` |
| `GET /api/environments` | List environments | — | `[{key, name}]` |
| `PUT /api/environments/{env}` | Create/update environment | `{name}` (defaults to key) | `{key, name}` |
| `DELETE /api/environments/{env}` | Delete environment and its state | — | `{ok: true}`; 409 if last |
| `PUT /api/environments/{env}/flags/{key}` | Set flag state in an environment | `State` | `State` |
| `POST /api/environments/{env}/evaluate/{key}` | Evaluate one flag | context (JSON, may be empty) | `{key, value, reason}` |
| `POST /api/environments/{env}/evaluate` | Evaluate all flags | context | `{key: value, ...}` |

`State`:
```json
{ "enabled": true, "default": false,
  "rules": [ { "conditions": [ { "attr": "country", "op": "in", "value": ["PL", "DE"] } ], "value": true } ] }
```
Omitted `default` becomes `false`; omitted `rules` becomes `[]`.

**Breaking change:** `/api/evaluate*` and `GET /api/flags/{key}` are removed. There are no consumers yet; SDKs (milestone 2) target the environment-scoped routes.

### Example
```
PUT  /api/environments/staging                {"name":"Staging"}
PUT  /api/flags/new-checkout                  {"description":"New checkout flow"}
PUT  /api/environments/staging/flags/new-checkout   {"enabled":true,"default":false,"rules":[...]}
POST /api/environments/staging/evaluate/new-checkout {"country":"PL"}
  -> {"key":"new-checkout","value":true,"reason":"rule:0"}
POST /api/environments/production/evaluate/new-checkout {"country":"PL"}
  -> {"key":"new-checkout","value":false,"reason":"disabled"}
```

## 6. Store (in-memory shape)
```
defs  map[flagKey]FlagDef
envs  map[envKey]Env
state map[envKey]map[flagKey]State
```
One `sync.RWMutex` guards all three; reads (evaluate) never touch SQLite. Same `ponytail:` ceiling as today: whole dataset in RAM, fine for thousands of flags × a handful of environments.

## 7. UI (planned)
- New `web/src/api.ts`: thin `fetch` wrappers.
- **Flags page**: one column per environment with an on/off toggle; create-flag form (key, description).
- **Environments page**: list, create, delete (last one blocked).
- Rule editing in the UI is **out of scope** here (arrives with segments, milestone 3); rules are edited through the API only.
- Other pages (Segments, Playground, API keys, Settings) stay on mock data.

## 8. Tests and validation
- `store_test.go` (plain `testing`, temp DB file): same flag evaluates differently in two environments; state survives reopening the DB; deleting an env removes its state; deleting the last env is rejected; an old-schema DB migrates into `production`.
- Gates: `go vet ./... && go test ./...`, `cd web && npm run check && npm run build`, then manual API and UI run.

## 9. Out of scope
Authentication and API keys (milestone 2), SDKs (milestone 2), segments (milestone 3), audit log (milestone 4), percentage rollouts / A/B (milestone 5), environment types, per-flag type (release/config/kill switch).

## 10. Decisions to confirm
| Decision | Chosen default |
|---|---|
| Environment in URL path vs query/header | Path |
| Keep old `/api/evaluate` as alias | No, remove |
| Environment attributes | Only `key`, `name` |
