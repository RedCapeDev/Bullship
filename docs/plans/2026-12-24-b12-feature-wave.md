# B12 Feature Wave Implementation Plan

**Goal:** Build the remaining features from the research of 2026-12-24: experiment screen, last config in SDKs, evaluation explanation, semver and regex operators, OpenFeature (OFREP), Prometheus safeguards, code references, outbound webhooks and an MCP server.

**Precondition:** B8 to B10 and the server part of B11 are on main.

## Requirements

- One binary, one SQLite file, one pod. No new Go or npm dependency.
- The evaluation path takes no lock and does no disk or network I/O.
- Every write goes through the existing Store methods, so permissions, change requests, experiment locks and audit apply without new code.
- Old SDKs keep working. Every wire change is additive.
- No request leaves the server to an address that a user without the right role chose.

## Work packages

| # | Package | Owner model | Wave | Migration | Why this model |
|---|---|---|---|---|---|
| T1 | Experiment screen | medium | 1 | none | UI with several states |
| T2 | Last config in the Go and TypeScript SDK | medium | 1 | none | Failure behaviour matters |
| T3 | Explanation in the Playground | medium | 1 | none | Touches the evaluation package |
| T4 | Operators `semver_*` and `regex` | small | 1 | none | Small, closed, table tests |
| T5 | OFREP endpoints | medium | 1 | none | Public contract |
| T6 | Prometheus safeguards | medium | 2 | none | State machine already exists |
| T7 | Code references | medium | 2 | 17 | New table and command |
| T8 | Outbound webhooks | medium | 2 | 18 | Secrets and network, needs a strict review |
| T9 | MCP server | medium | 2 | none | Needs T7, T3 |

The strongest model writes this plan, reviews every diff, merges the packages, and runs the full suite. Each package is built in its own working copy.

## Rules for every package

- No comments in code. No em dashes. Errors wrap the `store` sentinels.
- Tests go through HTTP with `newTestApp` and `do` where there is a route. Bugs found on the way are reported, not silently worked around.
- Run only the tests of the package while working. The full suite runs once per merge.
- A limit for every list, body, string and queue that a caller controls.

---

## T1: Experiment screen

**Files:** create `web/src/pages/Experiments.svelte`; modify `web/src/api.ts`, `web/src/App.svelte`, `web/src/store.svelte.ts`, `web/src/pages/Flags.svelte`.

- Menu item "Experiments" under "Feature flags". List: name, flag, environment, state, start date.
- Form for a draft: key, name, environment, flag, rule (only rules with variants), control variant, 1 to 5 metrics with kind, direction and one primary.
- Detail: first a plain sentence for the primary metric, for example "Variant B raises purchase by 0.8 percentage points (interval 0.2 to 1.4)". Then per metric a table and an interval chart in SVG with a zero line. Conversion differences are percentage points, value differences are plain numbers.
- Warnings: bad sample ratio (no verdict shown), mismatched events, less than 7 days since the start, and that only the Go SDK and the TypeScript SDK with `experiments: true` send data.
- Actions: start, stop, ship (choose the variant, confirm), delete. After a ship in a protected environment show the change request.
- `Flags.svelte` marks a flag with a running experiment and links to it.
- Accessibility: labels on every control, status not by colour alone, text alternative for the chart, keyboard use.

**Check:** `npm run check`, `npm run build`, and a browser run with screenshots in light and dark theme against the real binary with at least 4,000 users with a real difference.

## T2: Last config in SDKs

**Files:** `sdk/go/cache.go`, `cache_test.go`, `client.go`; `sdk/js/src/index.ts`, tests; README.

- Go: `Options.CacheFile string`. After each new config the SDK writes `{url, env, config}` to a temporary file in the same directory with mode 0600, then renames it. Writing happens on a background goroutine, at most once a second, and never blocks evaluation.
- At start the SDK first tries the server. If no config arrived after 3 seconds, or the first attempt failed, it applies the file and `Ready` closes. 401 and 403 never use the file. A live config always replaces it. A file for another URL or environment, a broken file or one over 16 MiB is ignored and reported through `OnError`.
- TypeScript: `storage?: { load(): string | null | Promise<string | null>; save(data: string): void | Promise<void> }`, because the SDK also runs in browsers. The stored record holds url, env, context and values. Values are used only for the same context, because they were evaluated for it. Same timing rules.

**Tests:** server down at start, server slow, wrong environment, broken file, 401, live config replaces the file, context change in TypeScript, failing storage does not break the client.

## T3: Explanation

**Files:** create `eval/explain.go`, `explain_test.go`; modify `internal/server/envs.go`, `Playground.svelte`, `api.ts`.

- `func (c *Config) Explain(key string, ctx map[string]any) (Explanation, bool)` returns value, reason, `enabled`, and per rule: `outcome` (`matched`, `conditions`, `rollout`, `not_reached`), each condition with attribute, operator, expected value, actual value, `missing` and `matched`, the segment it came from, and for a rollout the attribute, whether it was missing, the bucket percent and the limit.
- It must give the same value and reason as `Evaluate` for every input. A test compares both on 10,000 random flags and contexts.
- `POST /api/environments/{env}/explain/{key}` for users and admin keys who can see the project, 404 otherwise. SDK keys get 403, because rules are not public. It does not count as an evaluation.
- The Playground lists the rules with a clear mark for the first failed condition.

## T4: Operators

**Files:** `eval/eval.go`, new `eval/operators.go`, tests; `internal/store/segments.go`, the other condition validators, the three condition editors.

- `semver_eq`, `semver_gt`, `semver_lt`, `semver_gte`, `semver_lte`: Semantic Versioning 2.0.0 precedence, including prerelease order. A leading `v` and missing minor or patch are accepted, build metadata is ignored. A value that is not a version does not match.
- `regex`: Go RE2 syntax, which has linear run time. Pattern at most 256 bytes, value at most 4 KiB. Compiled patterns are kept in a bounded cache without a lock on the read path.
- Invalid operands give 400 when the flag or segment is saved.
- An older Go SDK does not know the operators and treats the condition as not matched. README and the form say so.

## T5: OFREP

**Files:** create `internal/server/ofrep.go`, `ofrep_test.go`; README, `docs/arc42.md` ADR 8.

- `POST /ofrep/v1/evaluate/flags/{key}` and `POST /ofrep/v1/evaluate/flags`, protocol 0.4.0. Server and client keys through `Authorization: Bearer` or `X-API-Key`. The environment and projects come from the key.
- `context.targetingKey` is also used as `userId` when `userId` is missing.
- Reasons: `disabled` gives `DISABLED`, a rule gives `TARGETING_MATCH`, a rule with rollout or variants gives `SPLIT`, no matching rule gives `DEFAULT`. `variant` is `rule-<n>-variant-<m>`, `rule-<n>` or `default`.
- Bulk returns a strong `ETag` and answers 304 for a matching `If-None-Match`. Errors use the protocol bodies with `PARSE_ERROR`, `INVALID_CONTEXT` and `FLAG_NOT_FOUND`.
- Evaluations are counted like the existing evaluate routes, and CORS works like there.

## T6: Prometheus safeguards

**Files:** create `internal/server/release_metrics.go`, tests; modify `release_templates.go`, `ReleasePanel.svelte`.

- A safeguard has either `endpoint` with filters, or `query`, `op` (`<` or `>`) and `value`. The safeguard trips when the comparison is true.
- Queries go only to `BULLSHIP_PROMETHEUS_URL`. Without it, starting a release with such a safeguard gives 400. No URL comes from the user.
- Every 30 seconds one pass checks active plans, outside any transaction and off the scheduler's goroutine. Equal queries run once. One query takes at most 5 seconds and one pass 20 seconds. Passes never overlap.
- No data, several series or an error do not trip the plan. The plan shows the last check and its error.
- Tripping uses the existing `tripPlan`, so pause, rollback, awaiting plans and audit behave the same.

## T7: Code references

**Files:** create `cmd/bullship/refs.go`, `internal/server/coderefs.go`, tests; migration 17; modify `Insights.svelte`, `Flags.svelte`, README.

- `bullship refs --repo <name> --dir . --url <server>` with the key in `BULLSHIP_API_KEY`. It reads the flag keys, walks the directory without following links, skips `.git`, `node_modules`, `vendor`, `dist`, binary files and files over 1 MiB, and matches keys only as whole tokens.
- `PUT /api/code-references/{repo}` replaces the references of one repository in one transaction: branch, commit, and per flag up to 100 places with path and line. No source text leaves the repository. At most 20,000 places and 100 repositories.
- Access: a flag update permission for every project that the references touch. References to flags the caller cannot see are left out without naming them.
- `GET /api/flags/{key}/code-references`. The stale list shows the number of places, and "No code references" only for flags covered by at least one scan.

## T8: Outbound webhooks

**Files:** create `internal/server/webhooks.go`, tests; migration 18; `web/src/pages/Webhooks.svelte`; `docs/operations.md`.

- Root admins manage webhooks: key, URL, format (`json` or `slack`), event types, projects, enabled. The URL and the signing secret are secrets: the API returns the host only, and the generated secret once.
- The `events` table is the queue. Each webhook keeps the id of the last delivered event and starts at the newest one. A worker outside every transaction sends up to 50 events per request in order. `json` bodies carry `X-Bullship-Signature: sha256=<hmac of timestamp.body>` and `X-Bullship-Timestamp`.
- 10 second timeout, retries with growing waits up to 15 minutes, disabled after 24 hours of failures with an audit event. A webhook more than 10,000 events behind skips ahead and says so.
- Events are filtered: no `before` and `data` in Slack messages, never data of `apikey.*`, `user.*`, `service_account.*`, `setting.*` and `webhook.*`. Webhook audit events do not hold the URL or secret.
- The client reuses the address guard of pipelines, blocks redirects, and reads at most 4 KiB of the answer.
- `POST /api/webhooks/{key}/test` sends a test event.

## T9: MCP server

**Files:** create `internal/server/mcp.go`, tests; README.

- `POST /mcp`, JSON-RPC, JSON answers only. Versions `2026-07-28` (stateless, `server/discover`, header check, errors `-32022` and header mismatch) and `2025-11-25` and `2025-06-18` (`initialize`, `notifications/initialized` gives 202). GET and DELETE give 405.
- Admin keys and service account keys only. Session cookies are refused, and a request with a foreign `Origin` gets 403.
- Each tool is one call to an existing route through the server's own handler with the caller's key, so permission, change requests, experiment locks, limits and audit are the same as in the API. Tools: `list_flags`, `get_flag`, `create_flag`, `set_flag_state`, `delete_flag`, `explain_flag`, `list_stale_flags`, `get_code_references`, `list_environments`, `create_change_request`, `list_experiments`, `get_experiment_results`.
- Arguments are placed in the path only after escaping. Tool results are at most 256 KiB. `delete_flag` is marked destructive and read tools are marked read only.

## Test plan

| Area | Unit | HTTP | Browser | Other |
|---|---|---|---|---|
| Evaluation (T3, T4) | table tests, random comparison | explain permissions | Playground | benchmark of `Evaluate` before and after |
| SDK (T2) | cache file | fake server | none | full suite of both SDKs |
| Contract (T5, T9) | none | request and response bodies from the specification | none | none |
| Background work (T6, T8) | clock moved by hand | fake Prometheus and receiver | forms | race detector, close during a request |
| Schema (T7, T8) | none | limits, replace, permissions | lists | upgrade with data, backup and restore |

## Trade-offs

- Webhook secrets are stored readable, because signing needs them. A database backup therefore holds them. `docs/operations.md` says so.
- Code references trust the scanner. They help to clean up and never delete a flag.
- MCP reuses HTTP routes instead of the Store. It costs one more JSON round trip and removes a second place for permission mistakes.

## Pull requests

1. Go and TypeScript SDK for B11, faster ingest, this plan.
2. T1. 3. T3, T4 and T5. 4. T2. 5. T6. 6. T7 and T8. 7. T9 and the documents.
