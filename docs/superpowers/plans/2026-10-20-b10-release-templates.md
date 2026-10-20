# B10 Release Templates and Safeguards Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Teams define a release template (1% → 10% → 50% → 100%), apply it to a (flag, env), and Bullship walks the flag through the milestones: manually, on a timer, through change requests where the env requires them, and with B9 signals pausing or rolling back the release. Unleash gates release templates and safeguards behind Enterprise.

**Architecture:** `releases.go` holds templates and release plans (two tables, one appended migration). A plan is a small state machine driven by five inputs: HTTP actions, the durable scheduler job `release.advance`, B9 signals (`App.OnSignal`), and B7 change-request outcomes (`App.OnChangeRequest`). Every transition runs in one SQLite transaction that updates the plan row, writes the env state (or creates a change request), schedules or cancels the timer job and records an audit event. Bullship computes no metrics; thresholds live in the alerting system that sends the signal.

**Tech Stack:** Go stdlib, `modernc.org/sqlite` (existing), Svelte 5 + TypeScript (existing), plain `testing` + `httptest`.

**Spec:** [docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md](../specs/2026-10-20-beyond-unleash-oss-design.md) §6 B10 and §7 call 5. Contract: [milestones index](2026-10-20-milestones-index.md), "B10: produces".

**Precondition:** every earlier row of the index has merged, including M5 (`eval.Rule` with `Rollout`, `Rule.Validate`), B9 (`App.OnSignal`, `flatten`, signal endpoints) and B7. B7 provides the seams this plan uses (see `## Contract deviations`): `Store.PutStateTx`, `Scheduler.AfterCommit`, `App.withTx` (commit, then the after-commit funcs run; rollback discards them), `Store.CRRequired`, `App.CreateChangeRequest` and `App.OnChangeRequest`.

## Global Constraints

- No new Go dependencies; no new files besides `releases.go`, `releases_test.go`, `web/src/pages/Releases.svelte`.
- Schema change is **one appended element** of `migrations`. Never edit existing elements.
- Errors are plain text via `http.Error`; status comes only from `ErrInvalid` 400, `ErrNotFound` 404, `ErrConflict` 409.
- Plan states, exactly: `active paused awaiting_approval completed rolled_back`. Scheduler job kind, exactly: `release.advance`.
- One unfinished plan (`active`, `paused` or `awaiting_approval`) per (flag, env); a second `POST` gives 409.
- `advance_after` is a Go duration string (`time.ParseDuration`), `> 0`; `""` means manual.
- Audit event types: `release.started`, `release.advanced`, `release.paused`, `release.resumed`, `release.completed`, `release.rolled_back`. Data carries the plan JSON.
- Gates for every task: `go vet ./... && go test -race ./...`; UI tasks add `cd web && npm run check && npm run build`.
- Known ceilings get a `ponytail:` comment.

## Release plan state table

`—` = 409 `Conflict` (action) or silently ignored (timer, signal, CR outcome). Milestone indices: *live* = what the env currently serves, `Current` = live milestone, except in `awaiting_approval` where it is the milestone the pending CR would make live.

| State \ input | advance (HTTP) | pause | resume | rollback | timer | signal, no rollback | signal, rollback | CR applied | CR rejected/cancelled/conflict/failed |
|---|---|---|---|---|---|---|---|---|---|
| `active` | last milestone → `completed`; else `Current+1` and write it: direct env → `active` (timer rescheduled), CR env → `awaiting_approval` + `PendingCR` | → `paused`, timer cancelled | — | write `Current-1` (or base state if `Current==0`) → `rolled_back`, timer cancelled | same as advance | → `paused`, timer cancelled | same as rollback | ignored | ignored |
| `paused` | — | — | → `active`, timer rescheduled from now | same as active | ignored (timer was cancelled; stale guard) | stays `paused` | same as rollback | ignored | ignored |
| `awaiting_approval` | — | — | — | — (cancel the CR first) | ignored | stays; sets `tripped` | stays; sets `tripped` (`ponytail:` no rollback with a CR pending) | → `active`, or `paused` if `tripped`; `MilestoneStartedAt=now`; `PendingCR=nil` | start CR → `rolled_back` (nothing was ever written); advance CR → `Current-1`, `paused`; `PendingCR=nil` |
| `completed` | — | — | — | — | ignored | ignored | ignored | ignored | ignored |
| `rolled_back` | — | — | — | — | ignored | ignored | ignored | ignored | ignored |

Rollback and safeguard rollback write state under `withCRBypass` (design call, same reasoning as §7 call 4: an emergency stop must not wait for approval).

## Review Focus

1. A stale or late timer (after pause, rollback, resume, or a manual advance) must not advance the plan. The job `ref` is `<planID>:<current>`; the handler ignores any other combination. Tested in Task 2.
2. Editing or deleting a template mid-release must not change a running plan: plans snapshot the milestones at start. Tested in Task 2.
3. Deleting the flag during a release: the next advance ends the plan as `rolled_back` and returns no error, so the scheduler job does not retry forever. Tested in Task 2.
4. A rejected or cancelled change request must not strand the plan in `awaiting_approval` or leave a milestone half-applied. Tested in Task 4.
5. A safeguard signal that arrives while a CR is pending must not be lost: the plan becomes `paused` when the CR lands. Signals that do not match the endpoint or filters, repeat after pausing, or hit a finished plan change nothing. Tested in Tasks 3 and 4.

---

### Task 1: Templates (schema, store, routes)

**Files:**
- Create: `releases.go`, `releases_test.go`
- Modify: `migrate.go` (append one migration), `app.go` (routes)

**Interfaces:**
- Consumes: `eval.Rule`, `Rule.Validate() error` (M5); `validKey`, `ErrInvalid/ErrNotFound`, `reply`, `decode` (M1); `migrations` (B2).
- Produces (contract types, JSON tags added):
```go
type ReleaseMilestone struct { Name string `json:"name"`; Rules []eval.Rule `json:"rules"`; AdvanceAfter string `json:"advance_after"` }
type ReleaseTemplate  struct { Key string `json:"key"`; Name string `json:"name"`; Description string `json:"description"`; Milestones []ReleaseMilestone `json:"milestones"` }
func validateTemplate(t ReleaseTemplate) error                          // ErrInvalid
func (a *App) listTemplates() ([]ReleaseTemplate, error)                // ordered by key
func (a *App) putTemplate(ctx context.Context, t ReleaseTemplate) error // upsert
func (a *App) deleteTemplate(ctx context.Context, key string) error     // ErrNotFound
```
Routes: `GET /api/release-templates`, `PUT|DELETE /api/release-templates/{key}`. PUT body is a template without `key`; the path supplies it.

- [ ] **Step 1: Write the failing tests** in `releases_test.go`

```go
const gradualTmpl = `{"name":"Gradual","milestones":[
 {"name":"1%","rules":[{"conditions":[],"value":true,"rollout":{"percent":1}}],"advance_after":"1h"},
 {"name":"10%","rules":[{"conditions":[],"value":true,"rollout":{"percent":10}}],"advance_after":"24h"},
 {"name":"100%","rules":[{"conditions":[],"value":true}]}]}`

func TestTemplateCRUD(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/release-templates/gradual", gradualTmpl)
	code, body := do(t, srv, "GET", "/api/release-templates", "")
	var got []ReleaseTemplate
	if code != 200 || json.Unmarshal([]byte(body), &got) != nil || len(got) != 1 ||
		got[0].Key != "gradual" || len(got[0].Milestones) != 3 || got[0].Milestones[1].AdvanceAfter != "24h" {
		t.Fatalf("list = %d %s", code, body)
	}
	if code, _ := do(t, srv, "DELETE", "/api/release-templates/gradual", ""); code/100 != 2 { t.Fatal(code) }
	if code, _ := do(t, srv, "DELETE", "/api/release-templates/gradual", ""); code != 404 { t.Fatalf("second delete = %d", code) }
}

func TestTemplateValidation(t *testing.T) {
	_, srv := newTestApp(t)
	ok := `{"conditions":[],"value":true}`
	cases := map[string]struct{ path, body string }{
		"no milestones":   {"gradual", `{"name":"x","milestones":[]}`},
		"no name":         {"gradual", `{"name":"","milestones":[{"name":"a","rules":[` + ok + `]}]}`},
		"milestone name":  {"gradual", `{"name":"x","milestones":[{"name":"","rules":[` + ok + `]}]}`},
		"bad duration":    {"gradual", `{"name":"x","milestones":[{"name":"a","rules":[` + ok + `],"advance_after":"soon"}]}`},
		"negative":        {"gradual", `{"name":"x","milestones":[{"name":"a","rules":[` + ok + `],"advance_after":"-1h"}]}`},
		"invalid rule":    {"gradual", `{"name":"x","milestones":[{"name":"a","rules":[{"conditions":[],"value":true,"rollout":{"percent":150}}]}]}`},
		"bad key":         {"Bad_Key", `{"name":"x","milestones":[{"name":"a","rules":[` + ok + `]}]}`},
	}
	for name, c := range cases {
		if code, body := do(t, srv, "PUT", "/api/release-templates/"+c.path, c.body); code != 400 {
			t.Errorf("%s: code = %d (%s), want 400", name, code, body)
		}
	}
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test -race -run 'TestTemplate' ./...`
Expected: FAIL (404 on the routes / undefined `ReleaseTemplate`).

- [ ] **Step 3: Implement**
  - Append one migration to `migrations` (`migrate.go`) creating:
    - `release_templates(key TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', milestones TEXT NOT NULL)` (milestones is JSON);
    - `release_plans(id INTEGER PRIMARY KEY AUTOINCREMENT, template TEXT NOT NULL, flag TEXT NOT NULL, env TEXT NOT NULL, current_idx INTEGER NOT NULL, state TEXT NOT NULL, safeguards TEXT NOT NULL, milestones TEXT NOT NULL, base TEXT NOT NULL, job_id INTEGER, tripped INTEGER NOT NULL DEFAULT 0, pending_cr INTEGER, started_at TEXT NOT NULL, milestone_started_at TEXT NOT NULL)` (`current` is avoided as a column name);
    - `CREATE UNIQUE INDEX release_plans_one_unfinished ON release_plans(flag, env) WHERE state IN ('active','paused','awaiting_approval')`.
  - `validateTemplate`: name non-empty, ≥1 milestone, each milestone has a name, ≥1 rule, every `Rule.Validate()` nil, `AdvanceAfter` empty or `time.ParseDuration` > 0. Wrap with `fmt.Errorf("%w: ...", ErrInvalid)`.
  - Store/handlers in `releases.go` (`func (a *App) registerReleaseRoutes(mux *http.ServeMux)`, called from `(*App).Handler`). Use `a.db` directly; templates are not cached. PUT validates `validKey(key)` then `validateTemplate`.

- [ ] **Step 4: Run to verify it passes**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add releases.go releases_test.go migrate.go app.go
git commit -m "feat(b10): release templates"
```

---

### Task 2: Release plans, timer and manual actions (direct envs)

**Files:**
- Modify: `releases.go`, `app.go` (register handler, routes); `store.go`/`scheduler.go` only if a B7 seam is missing (Step 3 fallback)
- Test: `releases_test.go`

**Interfaces:**
- Consumes: Task 1 types; `Scheduler.Schedule/Cancel/Handle` (B6); `recordEvent` (M4); `withCRBypass` (B7); `Store.Get`, `Store.List("")` (to find a flag's project), `Store.Envs()`; `ReleaseTemplate` from Task 1.
- Produces:
```go
type ReleaseTemplate ... // Task 1
type Safeguard struct { Endpoint string `json:"endpoint"`; Filters []eval.Condition `json:"filters"`; Rollback bool `json:"rollback"` }
type ReleasePlan struct { ID int64 `json:"id"`; Template, Flag, Env string `json:"template"...`; Current int `json:"current"`
    State string `json:"state"`; Safeguards []Safeguard `json:"safeguards"`
    StartedAt, MilestoneStartedAt time.Time `json:"started_at"`/`json:"milestone_started_at"`; PendingCR *int64 `json:"pending_cr"`
    /* unexported: milestones []ReleaseMilestone; base State; jobID *int64; tripped bool */ }
type releaseView struct { ReleasePlan; Milestones []ReleaseMilestone `json:"milestones"` } // GET response
func releaseActionAllowed(state, action string) bool   // actions: advance pause resume rollback (state table, HTTP columns)
func (a *App) startRelease(ctx context.Context, env, flag, template string, sg []Safeguard) (ReleasePlan, error)
func (a *App) releaseAction(ctx context.Context, env, flag, action string) (ReleasePlan, error)
func (a *App) currentPlan(env, flag string) (releaseView, error)  // latest plan by id; ErrNotFound
func (a *App) releaseAdvanceJob(ctx context.Context, tx *sql.Tx, ref string) error // ref "<planID>:<current>"
```
Routes: `POST /api/environments/{env}/flags/{key}/release` body `{"template":"gradual","safeguards":[...]}` → 200 plan; `GET` same path → latest `releaseView` or 404; `POST .../release/{action}` → 200 plan; unknown action → 404; disallowed action → 409.

- [ ] **Step 1: Write the failing tests** in `releases_test.go`

```go
func releaseSetup(t *testing.T) (*App, *httptest.Server) {
	app, srv := newTestApp(t)
	put(t, srv, "/api/release-templates/gradual", gradualTmpl)
	put(t, srv, "/api/flags/new-checkout", `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/new-checkout", `{"enabled":false,"default":false,"rules":[]}`)
	return app, srv
}
func relURL(env string) string { return "/api/environments/" + env + "/flags/new-checkout/release" }
func startPlan(t *testing.T, srv *httptest.Server, body string) ReleasePlan {
	t.Helper()
	code, out := do(t, srv, "POST", relURL("production"), body)
	var p ReleasePlan
	if code != 200 || json.Unmarshal([]byte(out), &p) != nil { t.Fatalf("start = %d %s", code, out) }
	return p
}
func act(t *testing.T, srv *httptest.Server, action string, want int) ReleasePlan {
	t.Helper()
	code, out := do(t, srv, "POST", relURL("production")+"/"+action, "")
	if code != want { t.Fatalf("%s = %d %s, want %d", action, code, out, want) }
	var p ReleasePlan; _ = json.Unmarshal([]byte(out), &p); return p
}
func pendingRefs(t *testing.T, app *App) []string {
	t.Helper()
	rows, err := app.db.Query(`SELECT ref FROM jobs WHERE kind='release.advance' AND state='pending' ORDER BY id`)
	if err != nil { t.Fatal(err) }
	defer rows.Close()
	var refs []string
	for rows.Next() { var r string; rows.Scan(&r); refs = append(refs, r) }
	return refs
}
func fireAdvance(t *testing.T, app *App, ref string) {
	t.Helper()
	ctx := context.Background()
	if err := app.withTx(ctx, func(tx *sql.Tx) error { return app.releaseAdvanceJob(ctx, tx, ref) }); err != nil { t.Fatal(err) }
	app.db.Exec(`UPDATE jobs SET state='done' WHERE kind='release.advance' AND ref=?`, ref)
}
func livePercent(t *testing.T, app *App) float64 { // -1 = no rule, -2 = 100% rule without rollout
	t.Helper()
	f, _ := app.store.Get("production", "new-checkout")
	if len(f.Rules) == 0 { return -1 }
	if f.Rules[0].Rollout == nil { return -2 }
	return f.Rules[0].Rollout.Percent
}

func TestReleaseStartAppliesFirstMilestone(t *testing.T) {
	app, srv := releaseSetup(t)
	p := startPlan(t, srv, `{"template":"gradual"}`)
	f, _ := app.store.Get("production", "new-checkout")
	if p.State != "active" || p.Current != 0 || !f.Enabled || livePercent(t, app) != 1 { t.Fatalf("plan=%+v flag=%+v", p, f) }
	if refs := pendingRefs(t, app); len(refs) != 1 || refs[0] != fmt.Sprintf("%d:0", p.ID) { t.Fatalf("jobs = %v", refs) }
	if code, _ := do(t, srv, "POST", relURL("production"), `{"template":"nope"}`); code != 404 { t.Fatalf("unknown template = %d", code) }
}

func TestReleaseOnePerFlagEnv(t *testing.T) {
	_, srv := releaseSetup(t)
	startPlan(t, srv, `{"template":"gradual"}`)
	if code, _ := do(t, srv, "POST", relURL("production"), `{"template":"gradual"}`); code != 409 { t.Fatalf("second start = %d", code) }
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/environments/staging/flags/new-checkout", `{"enabled":false,"default":false,"rules":[]}`)
	if code, _ := do(t, srv, "POST", relURL("staging"), `{"template":"gradual"}`); code != 200 { t.Fatalf("other env = %d", code) }
}

func TestReleaseAdvanceToCompletion(t *testing.T) {
	app, srv := releaseSetup(t)
	startPlan(t, srv, `{"template":"gradual"}`)
	if p := act(t, srv, "advance", 200); p.Current != 1 || p.State != "active" || livePercent(t, app) != 10 { t.Fatalf("%+v", p) }
	if p := act(t, srv, "advance", 200); p.Current != 2 || livePercent(t, app) != -2 { t.Fatalf("%+v", p) }
	if refs := pendingRefs(t, app); len(refs) != 0 { t.Fatalf("last milestone has no timer, jobs = %v", refs) }
	if p := act(t, srv, "advance", 200); p.State != "completed" || livePercent(t, app) != -2 { t.Fatalf("%+v", p) }
	act(t, srv, "advance", 409)
	startPlan(t, srv, `{"template":"gradual"}`) // finished plan frees the slot
}

func TestReleaseActionMatrix(t *testing.T) {
	want := map[string][]string{ // state -> allowed HTTP actions
		"active": {"advance", "pause", "rollback"}, "paused": {"resume", "rollback"},
		"awaiting_approval": {}, "completed": {}, "rolled_back": {},
	}
	for state, allowed := range want {
		for _, a := range []string{"advance", "pause", "resume", "rollback"} {
			got := releaseActionAllowed(state, a)
			if exp := slices.Contains(allowed, a); got != exp { t.Errorf("%s/%s = %v, want %v", state, a, got, exp) }
		}
	}
}

func TestReleasePauseCancelsTimerAndResumeRearms(t *testing.T) {
	app, srv := releaseSetup(t)
	p := startPlan(t, srv, `{"template":"gradual"}`)
	ref := fmt.Sprintf("%d:0", p.ID)
	if got := act(t, srv, "pause", 200); got.State != "paused" { t.Fatalf("%+v", got) }
	if len(pendingRefs(t, app)) != 0 { t.Fatal("pause must cancel the timer") }
	fireAdvance(t, app, ref) // stale delivery
	if cur, _ := app.currentPlan("production", "new-checkout"); cur.Current != 0 || cur.State != "paused" { t.Fatalf("stale timer moved plan: %+v", cur) }
	act(t, srv, "pause", 409); act(t, srv, "advance", 409)
	if got := act(t, srv, "resume", 200); got.State != "active" { t.Fatalf("%+v", got) }
	if len(pendingRefs(t, app)) != 1 { t.Fatal("resume must re-arm the timer") }
	act(t, srv, "resume", 409)
}

func TestReleaseTimerAdvancesAndStaleRefIgnored(t *testing.T) {
	app, srv := releaseSetup(t)
	p := startPlan(t, srv, `{"template":"gradual"}`)
	fireAdvance(t, app, fmt.Sprintf("%d:0", p.ID))
	if cur, _ := app.currentPlan("production", "new-checkout"); cur.Current != 1 || livePercent(t, app) != 10 { t.Fatalf("%+v", cur) }
	if refs := pendingRefs(t, app); len(refs) != 1 || refs[0] != fmt.Sprintf("%d:1", p.ID) { t.Fatalf("jobs = %v", refs) }
	fireAdvance(t, app, fmt.Sprintf("%d:0", p.ID)) // duplicate of the first timer
	if cur, _ := app.currentPlan("production", "new-checkout"); cur.Current != 1 { t.Fatalf("stale ref advanced: %+v", cur) }
}

func TestReleaseManualAdvanceCancelsOldTimer(t *testing.T) {
	app, srv := releaseSetup(t)
	p := startPlan(t, srv, `{"template":"gradual"}`)
	act(t, srv, "advance", 200)
	if refs := pendingRefs(t, app); len(refs) != 1 || refs[0] != fmt.Sprintf("%d:1", p.ID) { t.Fatalf("jobs = %v", refs) }
}

func TestReleaseRollback(t *testing.T) {
	app, srv := releaseSetup(t)
	startPlan(t, srv, `{"template":"gradual"}`)
	act(t, srv, "advance", 200)
	if p := act(t, srv, "rollback", 200); p.State != "rolled_back" || p.Current != 0 || livePercent(t, app) != 1 { t.Fatalf("%+v", p) }
	if len(pendingRefs(t, app)) != 0 { t.Fatal("rollback must cancel the timer") }
	act(t, srv, "rollback", 409)
	startPlan(t, srv, `{"template":"gradual"}`)
	if p := act(t, srv, "rollback", 200); p.State != "rolled_back" { t.Fatalf("%+v", p) }
	f, _ := app.store.Get("production", "new-checkout") // Current 0 restores the pre-release state
	if f.Enabled || len(f.Rules) != 0 { t.Fatalf("base not restored: %+v", f) }
}

func TestReleaseSnapshotSurvivesTemplateChange(t *testing.T) {
	app, srv := releaseSetup(t)
	startPlan(t, srv, `{"template":"gradual"}`)
	put(t, srv, "/api/release-templates/gradual", `{"name":"x","milestones":[{"name":"all","rules":[{"conditions":[],"value":true}]}]}`)
	do(t, srv, "DELETE", "/api/release-templates/gradual", "")
	act(t, srv, "advance", 200)
	if livePercent(t, app) != 10 { t.Fatalf("plan followed the edited template: %v", livePercent(t, app)) }
	code, body := do(t, srv, "GET", relURL("production"), "")
	var v releaseView
	if code != 200 || json.Unmarshal([]byte(body), &v) != nil || len(v.Milestones) != 3 { t.Fatalf("GET = %d %s", code, body) }
}

func TestReleaseFlagDeletedMidRelease(t *testing.T) {
	app, srv := releaseSetup(t)
	p := startPlan(t, srv, `{"template":"gradual"}`)
	do(t, srv, "DELETE", "/api/flags/new-checkout", "")
	fireAdvance(t, app, fmt.Sprintf("%d:0", p.ID)) // must not return an error
	if cur, _ := app.currentPlan("production", "new-checkout"); cur.State != "rolled_back" { t.Fatalf("%+v", cur) }
}

func TestReleaseGetAndUnknownAction(t *testing.T) {
	_, srv := releaseSetup(t)
	if code, _ := do(t, srv, "GET", relURL("production"), ""); code != 404 { t.Fatalf("no plan = %d", code) }
	startPlan(t, srv, `{"template":"gradual"}`)
	if code, _ := do(t, srv, "POST", relURL("production")+"/explode", ""); code != 404 { t.Fatalf("unknown action = %d", code) }
	if code, _ := do(t, srv, "POST", "/api/environments/production/flags/ghost/release", `{"template":"gradual"}`); code != 404 { t.Fatalf("unknown flag = %d", code) }
}

func TestReleaseRecordsEvents(t *testing.T) {
	app, srv := releaseSetup(t)
	startPlan(t, srv, `{"template":"gradual"}`)
	act(t, srv, "advance", 200); act(t, srv, "pause", 200); act(t, srv, "resume", 200); act(t, srv, "rollback", 200)
	evs, _ := app.store.Events(EventQuery{Limit: 100})
	seen := map[string]bool{}
	for _, e := range evs { if e.Flag == "new-checkout" { seen[e.Type] = true } }
	for _, ty := range []string{"release.started", "release.advanced", "release.paused", "release.resumed", "release.rolled_back"} {
		if !seen[ty] { t.Errorf("missing event %s (have %v)", ty, seen) }
	}
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test -race -run 'TestRelease' ./...`
Expected: FAIL with "undefined: ReleasePlan" / "undefined: releaseActionAllowed".

- [ ] **Step 3: Confirm the B7 transaction seams exist**

Use B7's `Store.PutStateTx(ctx, tx, env, key, st) error`, `Scheduler.AfterCommit(tx, f)` and `App.withTx(ctx, fn)` as they are. Every non-scheduler transaction in this plan goes through `a.withTx`, and scheduler handlers use the `tx` they receive (the B6/B7 run loop runs the after-commit funcs). If a seam is missing, stop and add it in B7's shape first. Do not create a parallel mechanism.

- [ ] **Step 4: Implement the plan engine in `releases.go`**
  - `releaseActionAllowed(state, action)`: exactly the HTTP columns of the state table.
  - `startRelease`, all inside one `a.withTx`:
    - Load the template; `ErrNotFound` if it is missing.
    - Find the flag's project via `a.store.List("")` (`ErrNotFound` when absent) and check that the env exists (`ErrNotFound`).
    - Capture `base` from `a.store.Get(env, flag)`. If absent, use `State{Enabled:false, Default: false}`.
    - Insert the plan; a unique index violation gives `ErrConflict`.
    - Apply milestone 0 (`applyMilestone`) and record `release.started`.
  - `applyMilestone(ctx, tx, plan, idx)`: writes `State{Enabled: true, Default: plan.base.Default, Rules: milestones[idx].Rules}` with `Store.PutStateTx`. Task 4 adds the CR branch to this function; here only the direct path exists. After a direct write: `Current = idx`, `State = active`, `MilestoneStartedAt = a.now()`, then `armTimer`. All time-dependent logic uses `a.now()` (never `time.Now`).
  - `armTimer(ctx, tx, plan)`: cancel `plan.jobID` if set; if the live milestone has `AdvanceAfter`, `Schedule(ctx, tx, "release.advance", fmt.Sprintf("%d:%d", plan.ID, plan.Current), a.now().Add(d))` and store the id; else `jobID = nil`.
  - **Tx rule:** `release.advance` and CR hooks run inside a caller-owned tx on the single DB connection. Their code paths (`releaseAdvanceJob`, `advance`, `applyMilestone`, `armTimer`, `releaseCRDone`, `loadPlan`/`savePlan`, `recordEvent`) use ONLY that `tx`, never `a.db`. In-memory reads (`a.store.Get`, `a.store.List`, `CRRequired`) are allowed. Events that would end in `.updated/.deleted/.revoked` are not used, so `Event.Before` is not required.
  - `advance(ctx, tx, plan)`: last milestone → `completed`, cancel timer, event `release.completed`; else `applyMilestone(plan.Current+1)`, event `release.advanced`.
  - `releaseAction`: `pause` (cancel timer, `release.paused`), `resume` (`armTimer`, `release.resumed`), `rollback` (`rollbackPlan`, see below), `advance`; each first checks `releaseActionAllowed` → `ErrConflict`; action names other than the four → `ErrNotFound`.
  - `rollbackPlan(ctx, tx, plan)`: write `milestones[Current-1].Rules` (or `base` when `Current==0`) under `withCRBypass(ctx)`, set `Current = max(Current-1, 0)`, `State = rolled_back`, cancel timer, event `release.rolled_back`. Shared with Task 3.
  - `releaseAdvanceJob(ctx, tx, ref)`: parse `ref`; load the plan; return nil unless `state == active && Current == ref's current` (stale guard); if the flag no longer exists (`a.store.Get` false on any env/flag check via `ErrNotFound` from the write), set `rolled_back`, cancel timer, event, return nil; otherwise `advance`. Register in `newApp`: `a.sched.Handle("release.advance", a.releaseAdvanceJob)`.
  - Helpers `loadPlan(tx, id)` / `savePlan(tx, p)` serialise `Safeguards`, `milestones`, `base` as JSON. Plans are read for GET with `a.db` outside a tx.

- [ ] **Step 5: Run to verify it passes**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add releases.go releases_test.go app.go
git commit -m "feat(b10): release plans with timer and manual actions"
```

---

### Task 3: Safeguards from B9 signals

**Files:**
- Modify: `releases.go`, `app.go` (register hook)
- Test: `releases_test.go`

**Interfaces:**
- Consumes: Task 2 (`rollbackPlan`, `loadPlan`/`savePlan`); B7's `App.withTx`; `App.OnSignal(fn func(ctx context.Context, endpoint string, payload map[string]any))`, `flatten(v any) map[string]any` (B9); `eval.Flag.Evaluate` (M1/M2).
- Produces:
```go
func matchFilters(filters []eval.Condition, payload map[string]any) bool // AND; empty filters match; payload is flattened here
func (a *App) releaseSafeguard(ctx context.Context, endpoint string, payload map[string]any)
```
Registered in `newApp`: `a.OnSignal(a.releaseSafeguard)`. `startRelease` now rejects (`ErrInvalid`) a safeguard with an empty `Endpoint`.

- [ ] **Step 1: Write the failing tests**

```go
// signalEndpoint creates a B9 endpoint and returns its bearer token (shown once by the PUT).
func signalEndpoint(t *testing.T, srv *httptest.Server, key string) string {
	t.Helper()
	code, body := do(t, srv, "PUT", "/api/signal-endpoints/"+key, `{"name":"`+key+`"}`)
	var out struct{ Token string `json:"token"` }
	if code/100 != 2 || json.Unmarshal([]byte(body), &out) != nil || out.Token == "" { t.Fatalf("endpoint = %d %s", code, body) }
	return out.Token
}
func sendSignal(t *testing.T, srv *httptest.Server, token, endpoint, body string) {
	t.Helper()
	if code, out := doAs(t, srv, token, "POST", "/api/signals/"+endpoint, body); code/100 != 2 { t.Fatalf("signal = %d %s", code, out) }
}
const firing = `[{"endpoint":"alerts","filters":[{"attr":"status","op":"eq","value":"firing"}],"rollback":%v}]`

func TestSafeguardPausesOnMatchingSignal(t *testing.T) {
	app, srv := releaseSetup(t)
	tok := signalEndpoint(t, srv, "alerts")
	startPlan(t, srv, fmt.Sprintf(`{"template":"gradual","safeguards":`+firing+`}`, false))
	sendSignal(t, srv, tok, "alerts", `{"status":"firing"}`)
	cur, _ := app.currentPlan("production", "new-checkout")
	if cur.State != "paused" || cur.Current != 0 || livePercent(t, app) != 1 { t.Fatalf("%+v", cur) }
	if len(pendingRefs(t, app)) != 0 { t.Fatal("timer must be cancelled") }
	sendSignal(t, srv, tok, "alerts", `{"status":"firing"}`) // repeat is a no-op
	if cur, _ = app.currentPlan("production", "new-checkout"); cur.State != "paused" { t.Fatalf("%+v", cur) }
}

func TestSafeguardIgnoresNonMatching(t *testing.T) {
	app, srv := releaseSetup(t)
	tok, other := signalEndpoint(t, srv, "alerts"), signalEndpoint(t, srv, "other")
	startPlan(t, srv, fmt.Sprintf(`{"template":"gradual","safeguards":`+firing+`}`, false))
	sendSignal(t, srv, tok, "alerts", `{"status":"resolved"}`)
	sendSignal(t, srv, other, "other", `{"status":"firing"}`)
	sendSignal(t, srv, tok, "alerts", `{}`)
	if cur, _ := app.currentPlan("production", "new-checkout"); cur.State != "active" { t.Fatalf("%+v", cur) }
}

func TestSafeguardRollsBackToPreviousMilestone(t *testing.T) {
	app, srv := releaseSetup(t)
	tok := signalEndpoint(t, srv, "alerts")
	startPlan(t, srv, fmt.Sprintf(`{"template":"gradual","safeguards":`+firing+`}`, true))
	act(t, srv, "advance", 200)
	sendSignal(t, srv, tok, "alerts", `{"status":"firing"}`)
	cur, _ := app.currentPlan("production", "new-checkout")
	if cur.State != "rolled_back" || cur.Current != 0 || livePercent(t, app) != 1 { t.Fatalf("%+v", cur) }
}

func TestSafeguardNestedPayloadAndFinishedPlan(t *testing.T) {
	app, srv := releaseSetup(t)
	tok := signalEndpoint(t, srv, "alerts")
	startPlan(t, srv, `{"template":"gradual","safeguards":[{"endpoint":"alerts","filters":[{"attr":"alerts.0.labels.severity","op":"eq","value":"critical"}],"rollback":false}]}`)
	sendSignal(t, srv, tok, "alerts", `{"alerts":[{"labels":{"severity":"critical"}}]}`)
	if cur, _ := app.currentPlan("production", "new-checkout"); cur.State != "paused" { t.Fatalf("%+v", cur) }
	act(t, srv, "rollback", 200)
	sendSignal(t, srv, tok, "alerts", `{"alerts":[{"labels":{"severity":"critical"}}]}`)
	if cur, _ := app.currentPlan("production", "new-checkout"); cur.State != "rolled_back" { t.Fatalf("finished plan changed: %+v", cur) }
}

func TestSafeguardValidation(t *testing.T) {
	_, srv := releaseSetup(t)
	if code, _ := do(t, srv, "POST", relURL("production"), `{"template":"gradual","safeguards":[{"endpoint":"","filters":[],"rollback":false}]}`); code != 400 {
		t.Fatalf("empty endpoint = %d", code)
	}
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test -race -run 'TestSafeguard' ./...`
Expected: FAIL (plans stay `active` after the signal; validation returns 200).

- [ ] **Step 3: Implement `matchFilters` and `releaseSafeguard` in `releases.go`**
  - `matchFilters`: `eval.Flag{Enabled: true, Default: false, Rules: []eval.Rule{{Conditions: filters, Value: true}}}.Evaluate(flatten(payload))` and report `reason == "rule:0"`. This reuses the evaluator's operators instead of re-implementing them.
  - `releaseSafeguard`: select plans with `state IN ('active','paused','awaiting_approval')`. For each plan, take each safeguard where `Endpoint == endpoint && matchFilters`. In one `a.withTx`, reload the plan and apply the state table's two signal columns (`rollback` safeguards win when several match):
    - `active` → `paused` (cancel the timer, record `release.paused`)
    - `paused` + rollback → `rollbackPlan`
    - `awaiting_approval` → set `tripped`

    Errors are logged, never returned, because the hook has no return value.
  - `startRelease`: reject empty `Endpoint`.

- [ ] **Step 4: Run to verify it passes**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add releases.go releases_test.go app.go
git commit -m "feat(b10): signal-driven safeguards"
```

---

### Task 4: Change-request environments

**Files:**
- Modify: `releases.go` (`applyMilestone` CR branch, `releaseCRDone`), `app.go` (register `OnChangeRequest`)
- Test: `releases_test.go`

**Interfaces:**
- Consumes: Task 2 `applyMilestone`; B7 seams from `## Contract deviations`: `func (s *Store) CRRequired(project, env string) bool`, `func (a *App) CreateChangeRequest(ctx context.Context, tx *sql.Tx, cr ChangeRequest) (ChangeRequest, error)` (creates directly in `in_review`), `func (a *App) OnChangeRequest(fn func(ctx context.Context, tx *sql.Tx, cr ChangeRequest))` (called inside the transaction that moves a CR to `applied`, `rejected`, `cancelled`, `conflict` or `failed`); `ChangeRequest`, `Change`.
- Produces: `func (a *App) releaseCRDone(ctx context.Context, tx *sql.Tx, cr ChangeRequest)` — ignores CRs that are not any plan's `pending_cr`; otherwise applies the state table's CR columns.

- [ ] **Step 1: Write the failing tests**

```go
func requireCR(t *testing.T, srv *httptest.Server) {
	t.Helper()
	put(t, srv, "/api/projects/default/environments/production/change-requests", `{"enabled":true,"required_approvals":1}`)
}
func getCR(t *testing.T, srv *httptest.Server, id int64) ChangeRequest {
	t.Helper()
	code, body := do(t, srv, "GET", fmt.Sprintf("/api/change-requests/%d", id), "")
	var cr ChangeRequest
	if code != 200 || json.Unmarshal([]byte(body), &cr) != nil { t.Fatalf("get CR = %d %s", code, body) }
	return cr
}
// approveAndApply approves as a second user (B4 user + session cookie; B7 approvals are by users only) and applies as admin.
func approveAndApply(t *testing.T, srv *httptest.Server, id int64) {
	t.Helper()
	if code, b := do(t, srv, "POST", "/api/users", `{"email":"approver@example.com","name":"Approver","password":"correct-horse-battery","root_role":"admin"}`); code/100 != 2 {
		t.Fatalf("create user = %d %s", code, b)
	}
	login, _ := http.NewRequest("POST", srv.URL+"/auth/login", strings.NewReader(`{"email":"approver@example.com","password":"correct-horse-battery"}`))
	login.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(login)
	if err != nil || res.StatusCode/100 != 2 { t.Fatalf("login = %v %v", res, err) }
	res.Body.Close()
	var cookie *http.Cookie
	for _, c := range res.Cookies() { if c.Name == "bullship_session" { cookie = c } }
	if cookie == nil { t.Fatal("no bullship_session cookie") }
	base := fmt.Sprintf("%s/api/change-requests/%d/", srv.URL, id)
	req, _ := http.NewRequest("POST", base+"approve", nil)
	req.AddCookie(cookie)
	res, err = http.DefaultClient.Do(req)
	if err != nil || res.StatusCode/100 != 2 { t.Fatalf("approve = %v %v", res, err) }
	res.Body.Close()
	if code, b := do(t, srv, "POST", fmt.Sprintf("/api/change-requests/%d/apply", id), ""); code/100 != 2 { t.Fatalf("apply = %d %s", code, b) }
}
func crSetup(t *testing.T) (*App, *httptest.Server, ReleasePlan) {
	app, srv := releaseSetup(t)
	requireCR(t, srv)
	return app, srv, startPlan(t, srv, `{"template":"gradual"}`)
}

func TestReleaseStartInProtectedEnvOpensCR(t *testing.T) {
	app, _, p := crSetup(t)
	if p.State != "awaiting_approval" || p.PendingCR == nil || p.Current != 0 { t.Fatalf("%+v", p) }
	if f, _ := app.store.Get("production", "new-checkout"); f.Enabled || len(f.Rules) != 0 { t.Fatalf("state written before approval: %+v", f) }
	if len(pendingRefs(t, app)) != 0 { t.Fatal("no timer before approval") }
}

func TestReleaseCRContent(t *testing.T) {
	_, srv, p := crSetup(t)
	cr := getCR(t, srv, *p.PendingCR)
	if cr.State != "in_review" || len(cr.Changes) != 1 || cr.Changes[0].Op != "set_state" || cr.Changes[0].Flag != "new-checkout" ||
		cr.Changes[0].Payload == nil || len(cr.Changes[0].Payload.Rules) != 1 || cr.Env != "production" { t.Fatalf("%+v", cr) }
}

func TestReleaseCRAppliedGoesActive(t *testing.T) {
	app, srv, p := crSetup(t)
	approveAndApply(t, srv, *p.PendingCR)
	cur, _ := app.currentPlan("production", "new-checkout")
	if cur.State != "active" || cur.PendingCR != nil || cur.Current != 0 || livePercent(t, app) != 1 { t.Fatalf("%+v", cur) }
	if refs := pendingRefs(t, app); len(refs) != 1 || refs[0] != fmt.Sprintf("%d:0", p.ID) { t.Fatalf("jobs = %v", refs) }
}

func TestReleaseActionsWhileAwaiting(t *testing.T) {
	_, srv, _ := crSetup(t)
	for _, a := range []string{"advance", "pause", "resume", "rollback"} { act(t, srv, a, 409) }
}

func TestReleaseStartCRRejectedRollsBack(t *testing.T) {
	app, srv, p := crSetup(t)
	if code, _ := do(t, srv, "POST", fmt.Sprintf("/api/change-requests/%d/reject", *p.PendingCR), ""); code/100 != 2 { t.Fatal(code) }
	cur, _ := app.currentPlan("production", "new-checkout")
	if cur.State != "rolled_back" || cur.PendingCR != nil || livePercent(t, app) != -1 { t.Fatalf("%+v", cur) }
	startPlan(t, srv, `{"template":"gradual"}`) // slot is free again
}

func TestReleaseAdvanceCRRejectedPauses(t *testing.T) {
	app, srv, p := crSetup(t)
	approveAndApply(t, srv, *p.PendingCR)
	fireAdvance(t, app, fmt.Sprintf("%d:0", p.ID)) // timer opens a CR for milestone 1
	cur, _ := app.currentPlan("production", "new-checkout")
	if cur.State != "awaiting_approval" || cur.Current != 1 || cur.PendingCR == nil { t.Fatalf("%+v", cur) }
	if code, _ := do(t, srv, "POST", fmt.Sprintf("/api/change-requests/%d/cancel", *cur.PendingCR), ""); code/100 != 2 { t.Fatal(code) }
	cur, _ = app.currentPlan("production", "new-checkout")
	if cur.State != "paused" || cur.Current != 0 || cur.PendingCR != nil || livePercent(t, app) != 1 { t.Fatalf("%+v", cur) }
	act(t, srv, "resume", 200)
}

func TestReleaseSafeguardWhileAwaitingPausesOnApply(t *testing.T) {
	app, srv := releaseSetup(t)
	requireCR(t, srv)
	tok := signalEndpoint(t, srv, "alerts")
	p := startPlan(t, srv, fmt.Sprintf(`{"template":"gradual","safeguards":`+firing+`}`, false))
	sendSignal(t, srv, tok, "alerts", `{"status":"firing"}`)
	if cur, _ := app.currentPlan("production", "new-checkout"); cur.State != "awaiting_approval" { t.Fatalf("%+v", cur) }
	approveAndApply(t, srv, *p.PendingCR)
	cur, _ := app.currentPlan("production", "new-checkout")
	if cur.State != "paused" || livePercent(t, app) != 1 || len(pendingRefs(t, app)) != 0 { t.Fatalf("%+v", cur) }
}

func TestReleaseRollbackBypassesCR(t *testing.T) {
	app, srv, p := crSetup(t)
	approveAndApply(t, srv, *p.PendingCR)
	if got := act(t, srv, "rollback", 200); got.State != "rolled_back" || got.PendingCR != nil { t.Fatalf("%+v", got) }
	if f, _ := app.store.Get("production", "new-checkout"); f.Enabled || len(f.Rules) != 0 { t.Fatalf("base not restored: %+v", f) }
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test -race -run 'TestReleaseStartInProtected|TestReleaseCR|TestReleaseAdvanceCR|TestReleaseSafeguardWhile|TestReleaseRollbackBypasses|TestReleaseActionsWhileAwaiting|TestReleaseStartCR' ./...`
Expected: FAIL (state written directly; plan `active`, `PendingCR` nil).

- [ ] **Step 3: Implement the CR branch**

In `applyMilestone`: when `a.store.CRRequired(project, env)`, build `ChangeRequest{Project, Env, Title: "Release <flag>: <milestone name>", Changes: []Change{{Op:"set_state", Flag, Payload: &st, BaseVersion: <flag_env version from a.store.Get>}}}`, call `a.CreateChangeRequest(ctx, tx, cr)`, set `State = awaiting_approval`, `Current = idx`, `PendingCR = &cr.ID`, cancel any timer, event `release.advanced` (or `release.started`). Store the flag's project on first use via `a.store.List("")` (private helper `flagProject`).

`releaseCRDone`: find the plan by `pending_cr = cr.ID` inside `tx` (tx only, no `a.db`); `applied` → `active` (or `paused` when `tripped`), `MilestoneStartedAt = a.now()`, clear `PendingCR`, `armTimer` unless paused; any other terminal CR state → state table's last column (`rolled_back` when `Current == 0` at start, else `Current-1` and `paused`). Register in `newApp`: `a.OnChangeRequest(a.releaseCRDone)`.

- [ ] **Step 4: Run to verify it passes**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add releases.go releases_test.go app.go
git commit -m "feat(b10): release milestones through change requests"
```

---

### Task 5: UI (Releases page and flag release panel)

**Files:**
- Create: `web/src/pages/Releases.svelte`
- Modify: `web/src/api.ts`, `web/src/pages/Flags.svelte` (release panel in the flag detail view), `web/src/App.svelte` (menu item `Releases` under "Feature flags")

**Interfaces:**
- Consumes: Task 1–4 routes; existing `api.ts` fetch wrappers (follow their style); `ReleasePlan`/`ReleaseTemplate` JSON shapes above.
- Produces in `api.ts`: `listTemplates()`, `putTemplate(key, t)`, `deleteTemplate(key)`, `getRelease(env, flag)` (404 → `null`), `startRelease(env, flag, template, safeguards)`, `releaseAction(env, flag, action)`; types `ReleaseTemplate`, `ReleaseMilestone`, `Safeguard`, `ReleasePlan` (`+ milestones` on GET).

- [ ] **Step 1: Implement the UI**
  - `Releases.svelte`: table of templates (key, name, milestone summary such as `1% → 10% → 100%`, derived from `rollout.percent`, delete button) and a "New template" form: key, name, and a milestone list where each row has a percent input and an optional `advance_after` input (empty = manual); each row becomes one rule `{conditions: [], value: true, rollout: {percent}}` (100 omits `rollout`). Shows the server's plain-text error inline on 400/409.
  - Release panel (in the flag detail view, per selected env): if `getRelease` is `null`, a template select, a safeguards textarea (one line per safeguard: `endpoint` or `endpoint:rollback`, no filters) and a "Start release" button. Otherwise: milestone stepper (current highlighted, past ticked), state badge, countdown to `milestone_started_at + advance_after` when active, buttons Advance / Pause / Resume / Rollback enabled per the state table, and for `awaiting_approval` a link to the change request (`#change-requests` page, id `pending_cr`).

- [ ] **Step 2: Run the UI gates**

Run: `cd web && npm run check && npm run build`
Expected: both succeed with no errors.

- [ ] **Step 3: Browser smoke test**

Run: `go run .`, open `http://localhost:8080`, sign in with the admin token. Check:
1. Releases page → New template: key `gradual`, milestones 1 / 10 / 100, `advance_after` `1h` on the first two → Save. The row shows `1% → 10% → 100%`.
2. Flags → open a flag → env `production` → select `gradual`, add safeguard `alerts:rollback`, click Start release: stepper shows milestone 1 highlighted, badge `active`, countdown ≈ 1h.
3. Click Advance: milestone 2, countdown resets. Click Pause: badge `paused`, countdown gone, Resume enabled. Resume → `active`.
4. Click Rollback: badge `rolled_back`, state back to milestone 1's rules. Start again is allowed.
5. Enable "Require change approval" on production (Settings), start a release: badge `awaiting_approval`, no action buttons enabled, link opens the change request.
6. Try to delete the template with an invalid second PUT (percent 150): inline error shows, nothing saved.

- [ ] **Step 4: Commit**

```bash
git add web/src
git commit -m "feat(b10): releases page and flag release panel"
```

---

### Task 6: Documentation

**Files:**
- Modify: `docs/arc42.md`, `docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md`

- [ ] **Step 1: Update arc42**
  - §5.2 building blocks: `releases.go`: templates, release plans, state machine; uses scheduler kind `release.advance`, `App.OnSignal`, `App.OnChangeRequest`.
  - §6 runtime: "Progressive release" sequence (start → milestone write or CR → timer → advance/complete; signal → pause/rollback) with the state table from this plan.
  - §8 crosscutting: rollback bypasses change requests (design call); plans snapshot milestones; timer jobs carry `ref = <planID>:<current>` as a stale guard.
  - §9 ADR rows: "Release plans are rows plus a durable job, not in-memory timers"; "Safeguards are signal-driven; Bullship computes no metrics" (spec §7 call 5).
  - §12 glossary: Release template, Release plan, Milestone, Safeguard.

- [ ] **Step 2: Flip the spec status**

In the roadmap spec, mark `### B10` as implemented (append ` *(implemented)*` to its heading) and update the §3 table row marker for release templates accordingly.

- [ ] **Step 3: Run the full gates**

Run: `go vet ./... && go test -race ./... && cd web && npm run check && npm run build`
Expected: all PASS.

- [ ] **Step 4: Commit**

```bash
git add docs
git commit -m "docs(b10): arc42 and spec status for release templates"
```

---

## Self-review

- **Spec coverage:** template = ordered milestones of M5 rules with optional `advance_after` (Task 1); apply creates a plan whose current milestone writes env state, via B7 when protected (Tasks 2, 4); manual advance and scheduler advance (Task 2); safeguards pause and optionally roll back to the previous milestone, no metrics engine (Task 3); one active plan per (flag, env) 409 (Task 2); UI and docs (Tasks 5, 6).
- **Types:** `ReleasePlan.Current` is the live milestone except in `awaiting_approval`. `releaseView`, `rollbackPlan` and `armTimer` keep the same names in Tasks 2–4, and all transactions use B7's `App.withTx`. The job ref format `<planID>:<current>` is identical in tests and implementation notes.
- **Review Focus:** items 1–3 are Task 2 tests, 4 is Task 4, 5 is Tasks 3 and 4.

## Contract deviations

1. **JSON tags** added to `ReleaseMilestone`, `ReleaseTemplate`, `Safeguard`, `ReleasePlan` (`name`, `rules`, `advance_after`, `key`, `description`, `milestones`, `endpoint`, `filters`, `rollback`, `id`, `template`, `flag`, `env`, `current`, `state`, `safeguards`, `started_at`, `milestone_started_at`, `pending_cr`). Field names and types unchanged. `ReleasePlan` gains unexported fields (`milestones`, `base`, `jobID`, `tripped`).
2. **B7 seam, state write inside a caller-owned transaction (provided by B7, used here).** `Scheduler.Handle` callbacks receive the scheduler's `tx` on the single DB connection, so `Store.PutState` would deadlock there. B10 consumes `Store.PutStateTx(ctx, tx, env, key, st) error`, `Scheduler.AfterCommit(tx, f)` and `App.withTx(ctx, fn)`.
3. **B7 seams used by B10:** `Store.CRRequired(project, env string) bool`; `App.CreateChangeRequest(ctx, tx, cr ChangeRequest) (ChangeRequest, error)` (creates directly in `in_review`); `App.OnChangeRequest(fn func(ctx, tx *sql.Tx, cr ChangeRequest))`, called inside the tx on transitions to `applied`, `rejected`, `cancelled`, `conflict`, `failed`.
4. **`withCRBypass` use:** index says "used only by CR apply and B9 actions"; B10 rollback (manual and safeguard) also uses it.
5. **B9 test assumption:** `PUT /api/signal-endpoints/{key}` on create returns JSON `{"token": "..."}`; `OnSignal` payload may be raw JSON-decoded (B10 calls `flatten` itself; idempotent on flat maps).
6. **B6 table assumption:** tests read `jobs(kind, ref, state)` directly (`pending`, `done`).
