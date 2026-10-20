# B7 Change Requests and Scheduled Changes Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A (project, env) can require review: direct state writes are refused with 409, and changes go through a change request (CR) that distinct approvers sign off, that applies atomically with version-conflict detection, and that can be scheduled. Unleash only offers this in Enterprise.

**Architecture:** `changerequests.go` holds a pure state machine (`crNext`), CR persistence and the apply routine. Apply runs inside one SQLite transaction. It checks every `flag_env.version` first, writes inside a `SAVEPOINT` so a failure rolls back cleanly, and queues the in-memory Store update through `Scheduler.AfterCommit`, which runs only after COMMIT. The same apply routine serves the manual `apply` action and the B6 `Scheduler` job `cr.apply`. Protection lives in `Store.PutStateTx`/`ClearStateTx`/`DeleteFlag` and is skipped only when the ctx carries `withCRBypass`.

**Tech Stack:** Go stdlib, `modernc.org/sqlite`, B6 `Scheduler`, B5 `Authz.Authorize`, B4 sessions, Svelte 5 UI, plain `testing`.

**Spec:** [docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md](../specs/2026-10-20-beyond-unleash-oss-design.md) §6 B7 and §7 call 10. Interface contract: [index](2026-10-20-milestones-index.md) "B7: produces".

**Precondition:** every earlier milestone in the index has merged, in particular B4 (users, sessions, `Principal.UserID`), B5 (`Authorize`, root roles), M4/B6 (`recordEvent`, `Events`) and B6 (`Scheduler`).

## Global Constraints

- No new Go dependencies. The Store read path stays RLock-only with no SQLite I/O.
- Schema change is **one appended element** of `migrations`; existing elements are never edited.
- Errors are plain text via `reply`; status comes only from `ErrInvalid` 400, `ErrNotFound` 404, `ErrConflict` 409, `ErrForbidden` 403.
- Direct write on a protected env returns 409 with the text `change request required`.
- `required_approvals ≥ 1`. States: `draft in_review approved scheduled applied rejected cancelled conflict failed`. Job kind: `cr.apply`.
- Approvers are distinct **users** (`Principal.Kind == "user"`) holding `changerequest.approve` for the env. The author cannot approve. Any edit after an approval resets approvals.
- Requests are env-scoped; `clear_state` deletes only that env's `flag_env` row. A missing row has version 0.
- Every Store write runs its SQL and `recordEvent` in one tx (M4). Audit types: `cr.created cr.updated cr.submitted cr.approved cr.rejected cr.cancelled cr.scheduled cr.applied cr.conflict cr.failed cr.settings`.
- Gates per task: `go vet ./... && go test -race ./...`; UI task adds `cd web && npm run check && npm run build`.
- Known ceilings get a `ponytail:` comment.
- Job handlers (`runCR`) touch the database only through the `*sql.Tx` they are given; time comes from `App.now` (via `Store.now`) so tests can fake the clock.

## Review Focus

1. A flag deleted (or otherwise unwritable) between approval and apply must leave **nothing** applied and the CR in `failed` with the reason. `TestCRApplyFailureRollsBack`, Task 3.
2. A double click on Apply, or two approved CRs on the same flag, must apply once. The second gets 409 and, in the second-CR case, state `conflict`. `TestCRApplyConflict`, Task 3.
3. Duplicate approvals, approvals by API keys/service accounts, and approvals by a user lacking `changerequest.approve` must not count. `TestCRApprovalFlow`, Task 2.
4. Cancelling a scheduled CR must cancel its job; a job that fires for a CR that is no longer `scheduled` is a no-op. `TestCRSchedule`, `TestCRRunIgnoresNonScheduled`, Task 3.
5. Turning protection off while a CR is approved must not strand it; apply still works. Protection of one project must not protect another project's flags. `TestCRApplyAfterProtectionOff` (Task 3), `TestProtectionIsPerProject` (Task 1).

---

### Task 1: Versions, settings and protection

**Files:**
- Modify: `migrate.go` (append one migration), `store.go` (State, PutState, DeleteFlag, DeleteEnv, DeleteProject, newStore), `app.go` (route registration)
- Create: `changerequests.go` (settings + bypass only in this task), `changerequests_test.go`
- Test: `changerequests_test.go`

**Interfaces:**
- Consumes: M1 `Store`, `State`, `PutState`; B2 `Project`, project-of-flag lookup in memory; B5 `Authorize`; M4 `recordEvent`; `newTestApp`, `do`, `put`.
- Produces (exactly the index contract plus):
  - `State.Version int64 \`json:"version"\``: read-only, bumped by `PutState`, ignored on input.
  - `type CRSettings struct { Project string \`json:"project"\`; Env string \`json:"env"\`; Enabled bool \`json:"enabled"\`; RequiredApprovals int \`json:"required_approvals"\` }`
  - `func withCRBypass(ctx context.Context) context.Context`
  - `func (s *Store) ClearState(ctx context.Context, env, key string) error`
  - `func (s *Store) CRSettings(project, env string) CRSettings` (default `Enabled=false, RequiredApprovals=1`; RLock only)
  - `func (s *Store) PutCRSettings(ctx context.Context, c CRSettings) error` (`ErrNotFound` unknown project/env; `ErrInvalid` when `RequiredApprovals < 1`)
  - private `func (s *Store) crProtected(project, env string) bool`
  - `func (s *Store) PutStateTx(ctx context.Context, tx *sql.Tx, env, key string, st State) error` and `func (s *Store) ClearStateTx(ctx context.Context, tx *sql.Tx, env, key string) error`: the SQL + `recordEvent` half of `PutState`/`ClearState`; they check protection (bypass-aware) and register the in-memory half (map update, `broker.Publish(env)`, config rebuild under the Store write lock) with `Scheduler.AfterCommit(tx, f)`. `PutState`/`ClearState` wrap them in `Store.withTx`. `Store` gains `sched *Scheduler` and `now func() time.Time`, set by `newApp` via `a.store.attach(a.sched, a.now)`.
  - `func (s *Store) CRRequired(project, env string) bool`
  - Routes `GET|PUT /api/projects/{project}/environments/{env}/change-requests` (settings, `Authorize(p, "project.manage", project, env)` on PUT).
  - Test helpers in `changerequests_test.go`: `newUser(t, a *App, email, rootRole string) (token string, id int64)` (`a.authz.CreateUser` + `Login`), `doUser(t, srv, token, method, path, body string) (int, string)` (sends `Cookie: bullship_session=<token>`), `stateOf(t, a *App, env, flag string) State` (via `a.store.List("")`), `protect(t, srv, project, env string, approvals int)` (PUT settings enabled).

- [ ] **Step 1: Write the failing tests** in `changerequests_test.go`

```go
func TestStateVersionIncrements(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	if v := stateOf(t, a, "production", "f").Version; v != 1 { t.Fatalf("version = %d, want 1", v) }
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true,"version":99}`)
	if v := stateOf(t, a, "production", "f").Version; v != 2 { t.Fatalf("version = %d, want 2 (input ignored)", v) }
}

func TestCRSettingsRoundTrip(t *testing.T) {
	_, srv := newTestApp(t)
	p := "/api/projects/default/environments/production/change-requests"
	if c, b := do(t, srv, "GET", p, ""); c != 200 || b != `{"project":"default","env":"production","enabled":false,"required_approvals":1}`+"\n" && b != `{"project":"default","env":"production","enabled":false,"required_approvals":1}` {
		t.Fatalf("default settings: %d %s", c, b)
	}
	if c, _ := do(t, srv, "PUT", p, `{"enabled":true,"required_approvals":0}`); c != 400 { t.Fatalf("approvals 0: %d, want 400", c) }
	if c, _ := do(t, srv, "PUT", p, `{"enabled":true,"required_approvals":2}`); c != 200 { t.Fatalf("put: %d", c) }
	if _, b := do(t, srv, "GET", p, ""); !strings.Contains(b, `"enabled":true,"required_approvals":2`) { t.Fatalf("got %s", b) }
	if c, _ := do(t, srv, "PUT", "/api/projects/default/environments/nope/change-requests", `{"enabled":true,"required_approvals":1}`); c != 404 { t.Fatalf("unknown env: %d, want 404", c) }
	if c, _ := do(t, srv, "PUT", "/api/projects/nope/environments/production/change-requests", `{"enabled":true,"required_approvals":1}`); c != 404 { t.Fatalf("unknown project: %d, want 404", c) }
}

func TestCRSettingsNeedProjectManage(t *testing.T) {
	a, srv := newTestApp(t)
	tok, _ := newUser(t, a, "v@x.io", "viewer")
	if c, _ := doUser(t, srv, tok, "PUT", "/api/projects/default/environments/production/change-requests", `{"enabled":true,"required_approvals":1}`); c != 403 { t.Fatalf("viewer PUT: %d, want 403", c) }
}

func TestProtectedEnvRejectsDirectWrites(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	protect(t, srv, "default", "production", 1)
	c, b := do(t, srv, "PUT", "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	if c != 409 || !strings.Contains(b, "change request required") { t.Fatalf("got %d %q", c, b) }
	put(t, srv, "/api/environments/staging/flags/f", `{"enabled":true,"default":true}`) // unprotected env
	if stateOf(t, a, "production", "f").Enabled { t.Fatal("protected write leaked") }
}

func TestProtectionIsPerProject(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/projects/p2", `{"name":"P2"}`)
	put(t, srv, "/api/flags/g", `{"description":"x","project":"p2"}`)
	protect(t, srv, "default", "production", 1)
	put(t, srv, "/api/environments/production/flags/g", `{"enabled":true,"default":true}`)
}

func TestClearStateAndBypass(t *testing.T) {
	a, srv := newTestApp(t)
	ctx := context.Background()
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	put(t, srv, "/api/environments/staging/flags/f", `{"enabled":true,"default":true}`)
	protect(t, srv, "default", "production", 1)
	if err := a.store.ClearState(ctx, "production", "f"); !errors.Is(err, ErrConflict) { t.Fatalf("protected ClearState: %v", err) }
	if err := a.store.PutState(ctx, "production", "f", State{}); !errors.Is(err, ErrConflict) { t.Fatalf("protected PutState: %v", err) }
	if err := a.store.ClearState(withCRBypass(ctx), "production", "f"); err != nil { t.Fatal(err) }
	if s := stateOf(t, a, "production", "f"); s.Enabled || s.Version != 0 { t.Fatalf("production after clear: %+v", s) }
	if !stateOf(t, a, "staging", "f").Enabled { t.Fatal("clear touched staging") }
}

func TestDeleteFlagGuard(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	protect(t, srv, "default", "production", 1)
	if c, _ := do(t, srv, "DELETE", "/api/flags/f", ""); c != 409 { t.Fatalf("delete enabled+protected: %d, want 409", c) }
	if err := a.store.ClearState(withCRBypass(context.Background()), "production", "f"); err != nil { t.Fatal(err) }
	if c, _ := do(t, srv, "DELETE", "/api/flags/f", ""); c/100 != 2 { t.Fatalf("delete after clear: %d", c) }
}

func TestDeleteEnvDropsSettings(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/environments/qa", `{"name":"QA"}`)
	protect(t, srv, "default", "qa", 1)
	do(t, srv, "DELETE", "/api/environments/qa", "")
	put(t, srv, "/api/environments/qa", `{"name":"QA"}`)
	if a.store.CRSettings("default", "qa").Enabled { t.Fatal("recreated env inherited protection") }
}
```
(`strings`, `errors`, `context` imports; simplify the first `GET` assertion in `TestCRSettingsRoundTrip` to `strings.TrimSpace(b) == ...` when writing.)

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'TestStateVersion|TestCRSettings|TestProtect|TestClearState|TestDeleteFlagGuard|TestDeleteEnvDrops' ./...`
Expected: FAIL, `undefined: withCRBypass` / `stateOf`.

- [ ] **Step 3: Migration.** Append one element to `migrations` in `migrate.go`:
  - `ALTER TABLE flag_env ADD COLUMN version INTEGER NOT NULL DEFAULT 0`, then `UPDATE flag_env SET version = 1` (an existing row is at least version 1; missing is 0).
  - `cr_settings(project TEXT NOT NULL, env TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 0, required_approvals INTEGER NOT NULL DEFAULT 1 CHECK(required_approvals >= 1), PRIMARY KEY(project, env))`.
  - `change_requests(id INTEGER PRIMARY KEY AUTOINCREMENT, project TEXT NOT NULL, env TEXT NOT NULL, title TEXT NOT NULL, state TEXT NOT NULL, author_id INTEGER NOT NULL DEFAULT 0, changes TEXT NOT NULL, approvals TEXT NOT NULL DEFAULT '[]', scheduled_at TEXT, job_id INTEGER, error TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL)` plus `CREATE INDEX change_requests_env ON change_requests(project, env, state)`.

- [ ] **Step 4: Implement** in `store.go` / `changerequests.go`:
  1. `State` gains `Version`; every state read path fills it from `flag_env.version`. `PutState` upserts with `version = version + 1` (new row = 1) and ignores the input value. Split `PutState` into `PutStateTx` + a `withTx` wrapper as in Interfaces. Add `Scheduler.AfterCommit` with `runAfterCommit`/`discardAfterCommit` and `Store.withTx` here (Task 3 adds the run-loop wiring and `lenAfterCommit`/`truncateAfterCommit`). Add `CRRequired` (= `CRSettings(...).Enabled`).
  2. `Store` gains `crSettings map[[2]string]CRSettings` (key `{project, env}`), loaded in `newStore`, guarded by the Store mutex.
  3. `crProtected(project, env)` reads that map. `PutState`, `ClearState` (new; `DELETE FROM flag_env`, event type is the existing state-update event, same publish) and `DeleteFlag` return `fmt.Errorf("%w: change request required", ErrConflict)` unless `bypassFrom(ctx)`. The project is the flag's project from the in-memory definition. `DeleteFlag` refuses only when some env that is protected for the flag's project has `Enabled == true` for it.
  4. `withCRBypass` stores an unexported ctx key; no HTTP path ever sets it.
  5. `DeleteEnv` / `DeleteProject` delete matching `cr_settings` rows in the same tx and map.
  6. `PutCRSettings` upserts, records `cr.settings` (Project, Env, Data = the settings), and updates the map after COMMIT.
  7. Register both settings routes with a handler that calls `Authorize` on PUT only and uses `decode` + `reply`. Add `ponytail:` on `crSettings`: "in memory, one entry per protected (project, env)".

- [ ] **Step 5: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS (M1/B1 tests unaffected).

- [ ] **Step 6: Commit**

```bash
git add migrate.go store.go app.go changerequests.go changerequests_test.go
git commit -m "feat(cr): state versions, per-env change-request settings and protection"
```

---

### Task 2: Change request lifecycle (no apply)

**Files:**
- Modify: `changerequests.go`, `app.go` (routes), `changerequests_test.go`

**Interfaces:**
- Consumes: Task 1 (`CRSettings`, `crProtected`, helpers); `Authorize`; `principalFrom`; `recordEvent`; `Store.Events`.
- Produces (index contract, with JSON tags added):
```go
type Change struct { Op string `json:"op"`; Flag string `json:"flag"`; Payload *State `json:"payload,omitempty"`; BaseVersion int64 `json:"base_version"` }
type Approval struct { UserID int64 `json:"user_id"`; At time.Time `json:"at"` }
type ChangeRequest struct { ID int64 `json:"id"`; Project string `json:"project"`; Env string `json:"env"`; Title string `json:"title"`; State string `json:"state"`
    AuthorID int64 `json:"author_id"`; Changes []Change `json:"changes"`; Approvals []Approval `json:"approvals"`
    ScheduledAt *time.Time `json:"scheduled_at,omitempty"`; Error string `json:"error,omitempty"`; CreatedAt time.Time `json:"created_at"`; UpdatedAt time.Time `json:"updated_at"` }
func crNext(from, action string, approvals, required int) (string, error)
func (a *App) CreateChangeRequest(ctx context.Context, tx *sql.Tx, cr ChangeRequest) (ChangeRequest, error)
func (a *App) OnChangeRequest(fn func(ctx context.Context, tx *sql.Tx, cr ChangeRequest))
func (s *Store) GetChangeRequest(id int64) (ChangeRequest, error)
func (s *Store) ChangeRequests(project, env, state string) ([]ChangeRequest, error)  // "" = no filter; newest first
func (s *Store) UpdateChangeRequest(ctx context.Context, id int64, title string, changes []Change) (ChangeRequest, error)
func (s *Store) CRAction(ctx context.Context, id int64, action string, at *time.Time) (ChangeRequest, error) // submit approve reject cancel (apply, schedule: Task 3)
```
  - Routes: `GET|POST /api/change-requests` (`?project=&env=&state=`), `GET|PUT /api/change-requests/{id}`, `POST /api/change-requests/{id}/{action}`. Create returns 200 with the CR (`reply`).
  - Test helpers: `crSetup(t, approvals int) (*App, *httptest.Server)` (flag `f` in `default`, protect production), `crBody(flag string) string`, `createCR(t, srv, token, body string) ChangeRequest`, `crAct(t, srv, token string, id int64, action, body string) (int, string)`.

**State-transition table** (everything not listed is `ErrConflict`; unknown state or action is `ErrInvalid`; `run` is the scheduler firing; `apply` and `run` nominally yield `applied`, the real outcome may be `conflict` or `failed`, see Task 3):

| from \ action | submit | approve | reject | cancel | apply | schedule | run | edit |
|---|---|---|---|---|---|---|---|---|
| draft | in_review | ✗ | ✗ | cancelled | ✗ | ✗ | ✗ | draft |
| in_review | ✗ | in_review (approvals < required) / approved (≥) | rejected | cancelled | ✗ | ✗ | ✗ | in_review |
| approved | ✗ | ✗ | rejected | cancelled | applied | scheduled | ✗ | in_review |
| scheduled | ✗ | ✗ | rejected | cancelled | ✗ | ✗ | applied | ✗ |
| applied, rejected, cancelled, conflict, failed | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ |

**Authorization** (handler, before the Store call; Store re-checks identity rules):
- list/get: authenticated, filtered by `CanSeeProject`. create: `state.write` on (project, env). `PUT`, `submit`: the author. `cancel`: author or `changerequest.approve`. `approve`/`reject`: `changerequest.approve` on (project, env); `approve` also needs `Kind == "user"`, `UserID != AuthorID`, and no earlier approval by that user.
- `AuthorID` = `Principal.UserID` (0 for API keys/service accounts). `ponytail:` any non-user principal with `state.write` counts as the author of an `AuthorID == 0` CR; they still can never approve.

- [ ] **Step 1: Write the failing tests** in `changerequests_test.go`

```go
func TestCRTransitions(t *testing.T) {
	states := []string{"draft", "in_review", "approved", "scheduled", "applied", "rejected", "cancelled", "conflict", "failed"}
	actions := []string{"submit", "approve", "reject", "cancel", "apply", "schedule", "run", "edit"}
	legal := map[[2]string]string{
		{"draft", "submit"}: "in_review", {"draft", "cancel"}: "cancelled", {"draft", "edit"}: "draft",
		{"in_review", "approve"}: "in_review", {"in_review", "reject"}: "rejected", {"in_review", "cancel"}: "cancelled", {"in_review", "edit"}: "in_review",
		{"approved", "reject"}: "rejected", {"approved", "cancel"}: "cancelled", {"approved", "apply"}: "applied",
		{"approved", "schedule"}: "scheduled", {"approved", "edit"}: "in_review",
		{"scheduled", "reject"}: "rejected", {"scheduled", "cancel"}: "cancelled", {"scheduled", "run"}: "applied",
	}
	for _, s := range states {
		for _, a := range actions {
			got, err := crNext(s, a, 1, 2) // 1 of 2 approvals
			if want, ok := legal[[2]string{s, a}]; ok {
				if err != nil || got != want { t.Errorf("%s+%s = %q, %v; want %q", s, a, got, err, want) }
			} else if !errors.Is(err, ErrConflict) {
				t.Errorf("%s+%s = %q, %v; want ErrConflict", s, a, got, err)
			}
		}
	}
	if got, _ := crNext("in_review", "approve", 2, 2); got != "approved" { t.Errorf("approve at quorum = %q", got) }
	if _, err := crNext("draft", "bogus", 0, 1); !errors.Is(err, ErrInvalid) { t.Errorf("unknown action: %v", err) }
	if _, err := crNext("bogus", "submit", 0, 1); !errors.Is(err, ErrInvalid) { t.Errorf("unknown state: %v", err) }
}

func TestCRCreateValidation(t *testing.T) {
	_, srv := crSetup(t, 1)
	set := `{"op":"set_state","flag":"f","payload":{"enabled":true,"default":true}}`
	cases := []struct{ name, body string; want int }{
		{"ok", `{"project":"default","env":"production","title":"t","changes":[` + set + `]}`, 200},
		{"unprotected env", `{"project":"default","env":"staging","title":"t","changes":[` + set + `]}`, 409},
		{"unknown env", `{"project":"default","env":"nope","title":"t","changes":[` + set + `]}`, 404},
		{"empty title", `{"project":"default","env":"production","title":"","changes":[` + set + `]}`, 400},
		{"no changes", `{"project":"default","env":"production","title":"t","changes":[]}`, 400},
		{"unknown flag", `{"project":"default","env":"production","title":"t","changes":[{"op":"clear_state","flag":"zz"}]}`, 400},
		{"duplicate flag", `{"project":"default","env":"production","title":"t","changes":[` + set + `,` + set + `]}`, 400},
		{"bad op", `{"project":"default","env":"production","title":"t","changes":[{"op":"delete","flag":"f"}]}`, 400},
		{"set without payload", `{"project":"default","env":"production","title":"t","changes":[{"op":"set_state","flag":"f"}]}`, 400},
		{"clear with payload", `{"project":"default","env":"production","title":"t","changes":[{"op":"clear_state","flag":"f","payload":{"enabled":true}}]}`, 400},
	}
	for _, c := range cases {
		if got, b := do(t, srv, "POST", "/api/change-requests", c.body); got != c.want { t.Errorf("%s: %d %s, want %d", c.name, got, b, c.want) }
	}
}

func TestCRCreateRecordsBaseVersion(t *testing.T) {
	a, srv := crSetup(t, 1)
	put(t, srv, "/api/flags/g", `{"description":"x"}`)
	if err := a.store.PutState(withCRBypass(context.Background()), "production", "f", State{Enabled: true, Default: json.RawMessage("true")}); err != nil { t.Fatal(err) }
	body := `{"project":"default","env":"production","title":"t","changes":[` +
		`{"op":"set_state","flag":"f","payload":{"enabled":false,"default":false}},{"op":"clear_state","flag":"g"}]}`
	cr := createCR(t, srv, "", body)
	if cr.State != "draft" || cr.Changes[0].BaseVersion != 1 || cr.Changes[1].BaseVersion != 0 { t.Fatalf("%+v", cr) }
}

func TestCRApprovalFlow(t *testing.T) {
	a, srv := crSetup(t, 2)
	alice, _ := newUser(t, a, "alice@x.io", "admin") // author; holds changerequest.approve but must not use it on her own CR
	bob, _ := newUser(t, a, "bob@x.io", "admin")
	carol, _ := newUser(t, a, "carol@x.io", "admin")
	viewer, _ := newUser(t, a, "v@x.io", "viewer")
	cr := createCR(t, srv, alice, crBody("f"))
	if c, _ := crAct(t, srv, alice, cr.ID, "approve", ""); c != 409 { t.Fatalf("approve draft: %d, want 409", c) }
	if c, _ := crAct(t, srv, alice, cr.ID, "submit", ""); c != 200 { t.Fatalf("submit: %d", c) }
	for _, tc := range []struct{ who string; tok string; want int }{
		{"author", alice, 403}, {"viewer", viewer, 403}, {"api key", testAdminToken, 403}, {"bob", bob, 200}, {"bob again", bob, 409},
	} {
		var c int
		if tc.tok == testAdminToken { c, _ = crAct(t, srv, "", cr.ID, "approve", "") } else { c, _ = crAct(t, srv, tc.tok, cr.ID, "approve", "") }
		if c != tc.want { t.Errorf("%s approve: %d, want %d", tc.who, c, tc.want) }
	}
	if got := createGet(t, srv, cr.ID); got.State != "in_review" || len(got.Approvals) != 1 { t.Fatalf("after 1 approval: %+v", got) }
	crAct(t, srv, carol, cr.ID, "approve", "")
	if got := createGet(t, srv, cr.ID); got.State != "approved" || len(got.Approvals) != 2 { t.Fatalf("after quorum: %+v", got) }
}

func TestCREditResetsApprovals(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice@x.io", "editor")
	bob, _ := newUser(t, a, "bob@x.io", "admin")
	cr := createCR(t, srv, alice, crBody("f"))
	crAct(t, srv, alice, cr.ID, "submit", "")
	crAct(t, srv, bob, cr.ID, "approve", "")
	if c, _ := doUser(t, srv, bob, "PUT", "/api/change-requests/"+itoa(cr.ID), crBody("f")); c != 403 { t.Fatalf("non-author edit: %d, want 403", c) }
	if c, b := doUser(t, srv, alice, "PUT", "/api/change-requests/"+itoa(cr.ID), `{"title":"v2","changes":[{"op":"clear_state","flag":"f"}]}`); c != 200 { t.Fatalf("edit: %d %s", c, b) }
	got := createGet(t, srv, cr.ID)
	if got.State != "in_review" || len(got.Approvals) != 0 || got.Title != "v2" || got.Changes[0].Op != "clear_state" { t.Fatalf("after edit: %+v", got) }
}

func TestCRRejectCancelAndRead(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice@x.io", "editor")
	eve, _ := newUser(t, a, "eve@x.io", "editor")
	bob, _ := newUser(t, a, "bob@x.io", "admin")
	one := createCR(t, srv, alice, crBody("f"))
	if c, _ := crAct(t, srv, eve, one.ID, "cancel", ""); c != 403 { t.Fatalf("stranger cancel: %d, want 403", c) }
	crAct(t, srv, alice, one.ID, "cancel", "")
	two := createCR(t, srv, alice, crBody("f"))
	crAct(t, srv, alice, two.ID, "submit", "")
	if c, _ := crAct(t, srv, bob, two.ID, "reject", ""); c != 200 { t.Fatalf("reject: %d", c) }
	if _, b := do(t, srv, "GET", "/api/change-requests?state=rejected", ""); !strings.Contains(b, `"id":`+itoa(two.ID)) || strings.Contains(b, `"id":`+itoa(one.ID)+",") { t.Fatalf("filter: %s", b) }
	if c, _ := do(t, srv, "GET", "/api/change-requests/9999", ""); c != 404 { t.Fatalf("unknown id: %d", c) }
	if c, _ := do(t, srv, "GET", "/api/change-requests/abc", ""); c != 400 { t.Fatalf("bad id: %d", c) }
	if c, _ := crAct(t, srv, bob, two.ID, "frobnicate", ""); c != 400 { t.Fatalf("unknown action: %d, want 400", c) }
}

func TestCRAuditEvents(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice@x.io", "editor")
	bob, _ := newUser(t, a, "bob@x.io", "admin")
	cr := createCR(t, srv, alice, crBody("f"))
	crAct(t, srv, alice, cr.ID, "submit", ""); crAct(t, srv, bob, cr.ID, "approve", "")
	evs, _ := a.store.Events(EventQuery{Limit: 100})
	seen := map[string]bool{}
	for _, e := range evs { seen[e.Type] = true }
	for _, ty := range []string{"cr.created", "cr.submitted", "cr.approved"} { if !seen[ty] { t.Errorf("missing event %s", ty) } }
}
```
`createGet(t, srv, id) ChangeRequest` is a GET + unmarshal helper; `itoa` is `strconv.FormatInt(id, 10)`. `crAct`/`createCR` with an empty token use `do` (admin API key); otherwise `doUser`. `crBody(flag)` returns a valid single `set_state` create body for `default`/`production`.

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'TestCR' ./...`
Expected: FAIL, `undefined: crNext` / `ChangeRequest`.

- [ ] **Step 3: Implement `crNext(from, action string, approvals, required int) (string, error)`** in `changerequests.go` as a literal `map[string]map[string]string` for the table above; `approve` from `in_review` returns `approved` when `approvals >= required`. Validate both names against the table first (`ErrInvalid`), then lookup (`ErrConflict` `fmt.Errorf("%w: cannot %s a %s change request", ErrConflict, action, from)`).

- [ ] **Step 4: Implement the Store methods and handlers.**
  - Every mutating method runs in one tx: load the CR row, `crNext`, identity checks (Interfaces), write, `recordEvent` (`cr.created`, `cr.updated`, `cr.submitted`, `cr.approved`, `cr.rejected`, `cr.cancelled`; `Project`, `Env`, `Data` = `{id, title, approvals}`), COMMIT. `recordEvent` requires `Before` for types ending in `.updated`: `cr.updated` passes the JSON of the CR before the edit; every other `cr.*` type passes nothing (`json.RawMessage("null")` where the field is required). The single SQLite connection serializes concurrent actions.
  - `App.CreateChangeRequest(ctx, tx, cr)` requires `CRSettings(project, env).Enabled` (else `ErrConflict`) and validates as the `TestCRCreateValidation` table says. `cr.State` must be `""`/`draft` or `in_review` (else `ErrInvalid`); `in_review` records `cr.created` with that state. It reuses the M1 state validation `PutState` uses (extract `validateState(State) error` if inline). For each change it reads `flag_env.version` in the tx into `BaseVersion` (no row = 0); `AuthorID` comes from `principalFrom(ctx).UserID`. Cap 100 changes (`ponytail:`). The POST handler calls it inside `a.store.withTx`.
  - `UpdateChangeRequest` runs `crNext(state, "edit", …)`, replaces title and changes (re-reading base versions), and sets `approvals = []`.
  - `approve` appends `Approval{UserID, s.now()}`; the target state comes from `crNext(state, "approve", len+1, CRSettings(project, env).RequiredApprovals)`. All timestamps (`CreatedAt`, `UpdatedAt`, approvals) use `s.now()`, never `time.Now()`.
  - JSON columns `changes`/`approvals` are `json.Marshal`ed slices.
  - `Store.crHooks []func(ctx context.Context, tx *sql.Tx, cr ChangeRequest)`; `App.OnChangeRequest` appends to it (`ponytail:` not mutex-guarded, register before serving). A private `s.notifyCR(ctx, tx, cr)` calls them and is invoked inside the tx whenever a CR reaches `applied`, `rejected`, `cancelled`, `conflict` or `failed` (Task 2 wires `reject`/`cancel`; Task 3 wires apply outcomes).
  - Handlers live in `changerequests.go`; `POST /api/change-requests/{id}/{action}` loads the CR, runs the `Authorize` rule for that action, then `CRAction`. `apply` and `schedule` return `ErrInvalid` until Task 3.

- [ ] **Step 5: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add changerequests.go changerequests_test.go app.go
git commit -m "feat(cr): change request lifecycle, approvals and audit events"
```

---

### Task 3: Apply, conflict detection, scheduling

**Files:**
- Modify: `scheduler.go` (after-commit registry), `store.go` (`withTx`), `changerequests.go`, `app.go` (register handler), `changerequests_test.go`
- Test: `scheduler_test.go` (after-commit), `changerequests_test.go`

**Interfaces:**
- Consumes: Tasks 1–2 (`PutStateTx`, `ClearStateTx`, `crNext`, `CRAction`); B6 `Scheduler.Handle/Schedule/Cancel/Start`, `jobs` table.
- Produces:
  - `scheduler.go`: `func (s *Scheduler) AfterCommit(tx *sql.Tx, f func())`; private `runAfterCommit(tx)`, `discardAfterCommit(tx)`, `lenAfterCommit(tx) int` and `truncateAfterCommit(tx, n int)`; `func (s *Store) withTx(ctx context.Context, fn func(tx *sql.Tx) error) error` in `store.go`. **B6's job runner calls `runAfterCommit` only after `tx.Commit()` succeeds and `discardAfterCommit` on rollback** (see Contract deviations).
  - `func (s *Store) applyCRTx(ctx context.Context, tx *sql.Tx, id int64, action string) (ChangeRequest, error)`: `action` is `apply` or `run`; returns the CR in its final state (`applied`, `conflict` or `failed`); the error is non-nil only for DB failures.
  - `func (s *Store) runCR(ctx context.Context, tx *sql.Tx, ref string) error`: the `cr.apply` handler; no-op (nil) when the CR is not `scheduled`.
  - `CRAction` gains `apply` (state.write; 200 with the CR on `applied`, else `ErrConflict` carrying `cr.Error`) and `schedule` (body `{"scheduled_at":"<RFC3339>"}`; must be after `s.now()`, else `ErrInvalid`; calls `Scheduler.Schedule(ctx, tx, "cr.apply", itoa(id), at)` and stores `job_id`, `scheduled_at`). `cancel` and `reject` from `scheduled` call `Scheduler.Cancel`.
  - `Store.sched *Scheduler` and `Store.now func() time.Time` are set by `newApp` via `a.store.initCR(a.sched, a.now)`, which registers `Handle("cr.apply", s.runCR)`. `Scheduler.Start` (B6) already runs overdue jobs at startup; B7 relies on that. `runCR`/`applyCRTx` use **only** the `*sql.Tx` they receive: any `a.db`/`s.db` call inside a job handler deadlocks on the single connection (in-memory reads such as `CRSettings` are fine).

**Apply algorithm** (`applyCRTx`; this is what the tests do not fully determine):
1. Load the CR; `crNext(state, action, …)` must succeed.
2. For every change read the current `flag_env.version` in the tx. If any differs from `BaseVersion`: set state `conflict`, `Error = "version moved: <flag> (<base> → <current>)"` (first mismatch), write nothing else, record `cr.conflict`, return.
3. `SAVEPOINT cr_apply`. Run each change with `s.PutStateTx` / `ClearStateTx` under `withCRBypass(ctx)`; these register their in-memory update via `Scheduler.AfterCommit(tx, …)`. On any error: `ROLLBACK TO cr_apply; RELEASE cr_apply`, and discard the closures registered since the savepoint (snapshot the registry length before; private `Scheduler.lenAfterCommit(tx)` / `truncateAfterCommit(tx, n)`), set state `failed`, `Error = err.Error()` (naming the flag), record `cr.failed` with the reason in `Data`, return. Otherwise `RELEASE`, set `applied`, record `cr.applied`.
4. The state write and event happen in the same tx in every outcome, so a conflict or failure is durable even though nothing was applied.
- Direct `apply`: `Store.withTx` → `applyCRTx`; the memory closures run after commit. `runCR` returns nil for every outcome except DB errors, so the job commits the `conflict`/`failed` CR row and ends `done`. The audit actor of a scheduled run is `system` (no principal), `Data.scheduled = true`. When the final state is `applied`, `rejected`, `cancelled`, `conflict` or `failed`, every registered `OnChangeRequest` func is called with the tx and the final CR, in the same tx (on `reject`/`cancel` in Task 2 as well); it cannot return an error and must use only `tx`.

- [ ] **Step 1: Write the failing tests**

In `scheduler_test.go`:
```go
func TestAfterCommitFromSchedulerJob(t *testing.T) {
	a, _ := newTestApp(t)
	var ran, failedRan atomic.Int32
	a.sched.Handle("t.hook.ok", func(ctx context.Context, tx *sql.Tx, ref string) error { a.sched.AfterCommit(tx, func() { ran.Add(1) }); return nil })
	a.sched.Handle("t.hook.err", func(ctx context.Context, tx *sql.Tx, ref string) error { a.sched.AfterCommit(tx, func() { failedRan.Add(1) }); return errors.New("boom") })
	tx, _ := a.db.Begin()
	a.sched.Schedule(context.Background(), tx, "t.hook.ok", "1", time.Now().Add(-time.Second))
	a.sched.Schedule(context.Background(), tx, "t.hook.err", "1", time.Now().Add(-time.Second))
	tx.Commit()
	waitFor(t, 5*time.Second, func() bool { return ran.Load() == 1 })
	time.Sleep(200 * time.Millisecond)
	if failedRan.Load() != 0 { t.Fatal("func ran for a rolled-back handler") }
}

func TestWithTxRunsAfterCommitOnly(t *testing.T) {
	a, _ := newTestApp(t)
	n := 0
	err := a.store.withTx(context.Background(), func(tx *sql.Tx) error {
		a.sched.AfterCommit(tx, func() { n++ })
		if n != 0 { t.Fatal("ran before commit") }
		return nil
	})
	if err != nil || n != 1 { t.Fatalf("err=%v n=%d, want nil/1", err, n) }
	err = a.store.withTx(context.Background(), func(tx *sql.Tx) error { a.sched.AfterCommit(tx, func() { n += 10 }); return errors.New("boom") })
	if err == nil || n != 1 { t.Fatalf("rollback must discard: err=%v n=%d", err, n) }
}

func TestOnChangeRequestFiresInsideTx(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice@x.io", "editor"); bob, _ := newUser(t, a, "bob@x.io", "admin")
	var got []string
	a.OnChangeRequest(func(ctx context.Context, tx *sql.Tx, cr ChangeRequest) {
		var st string
		if err := tx.QueryRow(`SELECT state FROM change_requests WHERE id = ?`, cr.ID).Scan(&st); err != nil || st != cr.State { t.Errorf("hook outside tx or stale: %q %v", st, err) }
		got = append(got, cr.State)
	})
	rej := createCR(t, srv, alice, crBody("f")); crAct(t, srv, alice, rej.ID, "submit", ""); crAct(t, srv, bob, rej.ID, "reject", "")
	app := approved(t, a, srv, alice, bob, crBody("f")); crAct(t, srv, alice, app.ID, "apply", "")
	if !slices.Equal(got, []string{"rejected", "applied"}) { t.Fatalf("hook states %v, want [rejected applied] (no call for draft/in_review/approved)", got) }
}

func TestAppCreateChangeRequestInReview(t *testing.T) {
	a, _ := crSetup(t, 1)
	var cr ChangeRequest
	err := a.store.withTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		cr, err = a.CreateChangeRequest(context.Background(), tx, ChangeRequest{Project: "default", Env: "production", Title: "t", State: "in_review",
			Changes: []Change{{Op: "set_state", Flag: "f", Payload: &State{Enabled: true, Default: json.RawMessage("true")}}}})
		return err
	})
	if err != nil || cr.State != "in_review" || cr.ID == 0 { t.Fatalf("%+v %v", cr, err) }
	err = a.store.withTx(context.Background(), func(tx *sql.Tx) error {
		_, err := a.CreateChangeRequest(context.Background(), tx, ChangeRequest{Project: "default", Env: "production", Title: "t", State: "applied"})
		return err
	})
	if !errors.Is(err, ErrInvalid) { t.Fatalf("state applied: %v", err) }
}
```
(`waitFor(t, d, cond)` polls every 10 ms, fails on timeout; add to `helpers_test.go` if B6 did not. `slices` import.)

In `changerequests_test.go`, helpers `approved(t, a, srv, authorTok, approverTok, body string) ChangeRequest` (create → submit → approve with required 1) and `bypassPut(t, a, env, flag string, st State)`:
```go
func TestCRApplyAtomic(t *testing.T) {
	a, srv := crSetup(t, 1)
	put(t, srv, "/api/flags/g", `{"description":"x"}`)
	alice, _ := newUser(t, a, "alice@x.io", "editor"); bob, _ := newUser(t, a, "bob@x.io", "admin")
	body := `{"project":"default","env":"production","title":"t","changes":[` +
		`{"op":"set_state","flag":"f","payload":{"enabled":true,"default":true}},{"op":"set_state","flag":"g","payload":{"enabled":true,"default":true}}]}`
	cr := approved(t, a, srv, alice, bob, body)
	if c, b := crAct(t, srv, alice, cr.ID, "apply", ""); c != 200 { t.Fatalf("apply: %d %s", c, b) }
	for _, k := range []string{"f", "g"} {
		if s := stateOf(t, a, "production", k); !s.Enabled || s.Version != 1 { t.Fatalf("%s: %+v", k, s) }
	}
	if got := createGet(t, srv, cr.ID); got.State != "applied" { t.Fatalf("state %q", got.State) }
	if c, _ := do(t, srv, "PUT", "/api/environments/production/flags/f", `{"enabled":false}`); c != 409 { t.Fatalf("direct write after apply: %d", c) }
	if c, _ := crAct(t, srv, alice, cr.ID, "apply", ""); c != 409 { t.Fatalf("second apply: %d, want 409", c) }
}

func TestCRApplyConflict(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice@x.io", "editor"); bob, _ := newUser(t, a, "bob@x.io", "admin")
	one := approved(t, a, srv, alice, bob, crBody("f"))
	two := approved(t, a, srv, alice, bob, crBody("f")) // same base version 0
	if c, _ := crAct(t, srv, alice, one.ID, "apply", ""); c != 200 { t.Fatalf("first: %d", c) }
	c, b := crAct(t, srv, alice, two.ID, "apply", "")
	if c != 409 { t.Fatalf("second: %d %s", c, b) }
	got := createGet(t, srv, two.ID)
	if got.State != "conflict" || !strings.Contains(got.Error, "f") { t.Fatalf("%+v", got) }
	if stateOf(t, a, "production", "f").Version != 1 { t.Fatal("conflicting CR changed state") }
}

func TestCRApplyConflictAllOrNothing(t *testing.T) {
	a, srv := crSetup(t, 1)
	put(t, srv, "/api/flags/g", `{"description":"x"}`)
	alice, _ := newUser(t, a, "alice@x.io", "editor"); bob, _ := newUser(t, a, "bob@x.io", "admin")
	body := `{"project":"default","env":"production","title":"t","changes":[` +
		`{"op":"set_state","flag":"f","payload":{"enabled":true,"default":true}},{"op":"set_state","flag":"g","payload":{"enabled":true,"default":true}}]}`
	cr := approved(t, a, srv, alice, bob, body)
	bypassPut(t, a, "production", "g", State{Enabled: false, Default: json.RawMessage("false")}) // moves g to version 1
	if c, _ := crAct(t, srv, alice, cr.ID, "apply", ""); c != 409 { t.Fatalf("apply: %d, want 409", c) }
	if s := stateOf(t, a, "production", "f"); s.Enabled || s.Version != 0 { t.Fatalf("f changed: %+v", s) }
	if got := createGet(t, srv, cr.ID); got.State != "conflict" { t.Fatalf("state %q", got.State) }
}

func TestCRApplyFailureRollsBack(t *testing.T) {
	a, srv := crSetup(t, 1)
	put(t, srv, "/api/flags/g", `{"description":"x"}`)
	alice, _ := newUser(t, a, "alice@x.io", "editor"); bob, _ := newUser(t, a, "bob@x.io", "admin")
	body := `{"project":"default","env":"production","title":"t","changes":[` +
		`{"op":"set_state","flag":"f","payload":{"enabled":true,"default":true}},{"op":"set_state","flag":"g","payload":{"enabled":true,"default":true}}]}`
	cr := approved(t, a, srv, alice, bob, body)
	if c, _ := do(t, srv, "DELETE", "/api/flags/g", ""); c/100 != 2 { t.Fatalf("delete g: %d", c) }
	if c, _ := crAct(t, srv, alice, cr.ID, "apply", ""); c != 409 { t.Fatalf("apply: %d, want 409", c) }
	got := createGet(t, srv, cr.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "g") { t.Fatalf("%+v", got) }
	if s := stateOf(t, a, "production", "f"); s.Enabled || s.Version != 0 { t.Fatalf("f applied despite failure: %+v", s) }
}

func TestCRClearStateApply(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice@x.io", "editor"); bob, _ := newUser(t, a, "bob@x.io", "admin")
	put(t, srv, "/api/environments/staging/flags/f", `{"enabled":true,"default":true}`)
	bypassPut(t, a, "production", "f", State{Enabled: true, Default: json.RawMessage("true")})
	cr := approved(t, a, srv, alice, bob, `{"project":"default","env":"production","title":"t","changes":[{"op":"clear_state","flag":"f"}]}`)
	crAct(t, srv, alice, cr.ID, "apply", "")
	if s := stateOf(t, a, "production", "f"); s.Enabled || s.Version != 0 { t.Fatalf("production: %+v", s) }
	if !stateOf(t, a, "staging", "f").Enabled { t.Fatal("clear_state touched staging") }
	if c, _ := do(t, srv, "DELETE", "/api/flags/f", ""); c/100 != 2 { t.Fatalf("delete after clear: %d (staging enabled is unprotected)", c) }
}

func TestCRApplyAfterProtectionOff(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice@x.io", "editor"); bob, _ := newUser(t, a, "bob@x.io", "admin")
	cr := approved(t, a, srv, alice, bob, crBody("f"))
	put(t, srv, "/api/projects/default/environments/production/change-requests", `{"enabled":false,"required_approvals":1}`)
	if c, b := crAct(t, srv, alice, cr.ID, "apply", ""); c != 200 { t.Fatalf("apply: %d %s", c, b) }
}

func TestCRApplyNeedsStateWrite(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice@x.io", "editor"); bob, _ := newUser(t, a, "bob@x.io", "admin")
	viewer, _ := newUser(t, a, "v@x.io", "viewer")
	cr := approved(t, a, srv, alice, bob, crBody("f"))
	if c, _ := crAct(t, srv, viewer, cr.ID, "apply", ""); c != 403 { t.Fatalf("viewer apply: %d, want 403", c) }
}

func TestCRSchedule(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice@x.io", "editor"); bob, _ := newUser(t, a, "bob@x.io", "admin")
	draft := createCR(t, srv, alice, crBody("f"))
	at := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if c, _ := crAct(t, srv, alice, draft.ID, "schedule", `{"scheduled_at":"`+at+`"}`); c != 409 { t.Fatalf("schedule draft: %d, want 409", c) }
	cr := approved(t, a, srv, alice, bob, crBody("f"))
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if c, _ := crAct(t, srv, alice, cr.ID, "schedule", `{"scheduled_at":"`+past+`"}`); c != 400 { t.Fatalf("past: %d, want 400", c) }
	if c, b := crAct(t, srv, alice, cr.ID, "schedule", `{"scheduled_at":"`+at+`"}`); c != 200 { t.Fatalf("schedule: %d %s", c, b) }
	var kind, state string
	a.db.QueryRow(`SELECT kind, state FROM jobs WHERE ref = ?`, itoa(cr.ID)).Scan(&kind, &state)
	if kind != "cr.apply" || state != "pending" { t.Fatalf("job %q %q", kind, state) }
	if got := createGet(t, srv, cr.ID); got.State != "scheduled" || got.ScheduledAt == nil { t.Fatalf("%+v", got) }
	crAct(t, srv, alice, cr.ID, "cancel", "")
	a.db.QueryRow(`SELECT state FROM jobs WHERE ref = ?`, itoa(cr.ID)).Scan(&state)
	if state != "cancelled" { t.Fatalf("job after cancel = %q", state) }
	if got := createGet(t, srv, cr.ID); got.State != "cancelled" { t.Fatalf("%+v", got) }
}

func TestCRRunIgnoresNonScheduled(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice@x.io", "editor")
	cr := createCR(t, srv, alice, crBody("f"))
	crAct(t, srv, alice, cr.ID, "cancel", "")
	tx, _ := a.db.Begin()
	if err := a.store.runCR(context.Background(), tx, itoa(cr.ID)); err != nil { t.Fatal(err) }
	tx.Commit()
	if got := createGet(t, srv, cr.ID); got.State != "cancelled" { t.Fatalf("%+v", got) }
	if stateOf(t, a, "production", "f").Enabled { t.Fatal("cancelled CR applied") }
}

func TestCRScheduledAppliesOverdueAtStartup(t *testing.T) {
	cfg := configFromEnv()
	cfg.DBPath, cfg.AdminToken = filepath.Join(t.TempDir(), "s.db"), testAdminToken
	a, err := newApp(cfg)
	if err != nil { t.Fatal(err) }
	srv := httptest.NewServer(a.Handler())
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	protect(t, srv, "default", "production", 1)
	alice, _ := newUser(t, a, "alice@x.io", "editor"); bob, _ := newUser(t, a, "bob@x.io", "admin")
	cr := approved(t, a, srv, alice, bob, crBody("f"))
	at := time.Now().Add(700 * time.Millisecond).UTC().Format(time.RFC3339Nano)
	if c, b := crAct(t, srv, alice, cr.ID, "schedule", `{"scheduled_at":"`+at+`"}`); c != 200 { t.Fatalf("schedule: %d %s", c, b) }
	srv.Close(); a.Close() // down before the job is due
	time.Sleep(900 * time.Millisecond)
	b, err := newApp(cfg)
	if err != nil { t.Fatal(err) }
	defer b.Close()
	waitFor(t, 5*time.Second, func() bool { got, _ := b.store.GetChangeRequest(cr.ID); return got.State == "applied" })
	if s := stateOf(t, b, "production", "f"); !s.Enabled || s.Version != 1 { t.Fatalf("after startup apply: %+v", s) }
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'TestAfterCommit|TestWithTx|TestOnChangeRequest|TestAppCreate|TestCRApply|TestCRSchedule|TestCRRun|TestCRClear|TestCRScheduled' ./...`
Expected: FAIL, `undefined: withTx` / `AfterCommit` / `runCR`.

- [ ] **Step 3: Implement `AfterCommit`/`withTx` in `scheduler.go` and `store.go`** with the signatures above. The run loop in B6 calls `runAfterCommit(tx)` right after a successful `tx.Commit()` and `discardAfterCommit(tx)` otherwise.

- [ ] **Step 4: Implement `Scheduler.AfterCommit` + `Store.withTx`, `applyCRTx`, `runCR`, the `apply` and `schedule` actions, `OnChangeRequest` invocation and the `cr.apply` handler registration** per the algorithm above. `withTx`: begin; `fn`; on error rollback + `discardAfterCommit`; else commit then `runAfterCommit`. Direct `apply` maps `conflict`/`failed` to `fmt.Errorf("%w: %s", ErrConflict, cr.Error)` after the tx ends. Nothing reachable from `runCR` may call `s.db`; a deadlock there is the failure mode.

- [ ] **Step 5: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add scheduler.go scheduler_test.go changerequests.go changerequests_test.go app.go helpers_test.go
git commit -m "feat(cr): atomic apply with version conflicts, scheduled apply via cr.apply"
```

---

### Task 4: UI: Change requests page and flag-toggle dialog

**Files:**
- Create: `web/src/pages/ChangeRequests.svelte`, `web/src/components/CRDialog.svelte`
- Modify: `web/src/api.ts`, `web/src/App.svelte` (menu entry "Change requests" under the Flags group, renders the page), `web/src/pages/Flags.svelte` (toggle handler)

**Interfaces:**
- Consumes: Task 2–3 routes; `GET /api/me` (B4) for the current user id; `GET /api/projects`, `GET /api/environments` (M1/B2).
- Produces in `api.ts`: types `ChangeRequest`, `Change`, `CRSettings` (mirroring the JSON tags above); `listCRs(f?: {project?: string; env?: string; state?: string})`, `getCR(id)`, `createCR(body)`, `updateCR(id, {title, changes})`, `crAction(id, action, body?)`, `getCRSettings(project, env)`, `putCRSettings(s)`.

- [ ] **Step 1: Implement `api.ts` wrappers** with the signatures above using the existing request helper (it already sends credentials and redirects to Login on 401; the thrown error exposes the HTTP status and body text, per M1).
- [ ] **Step 2: `ChangeRequests.svelte`** (Svelte 5 runes). Two sections:
  1. **Protected environments**: one row per (project, env) with a checkbox "Require change approval", a number input "Approvals" (min 1) and a Save button → `putCRSettings`. Replaces the Settings-mock row of the same name; the Settings page does not need to change.
  2. **Requests**: filter by state, a table (id, title, project/env, state badge, author, approvals `n/required`), and a detail panel for the selected row showing each change as op + flag + payload JSON, and the error text for `conflict`/`failed`. Buttons appear per state exactly as the transition table allows: Submit (draft, author), Approve/Reject (in_review, not the author, not already approved by me), Apply and Schedule (approved; Schedule shows a `datetime-local` input), Cancel (any non-terminal state, author or approver). A server 4xx shows its text inline.
- [ ] **Step 3: `CRDialog.svelte`**: props `project, env, flag, payload`; one title input; Create posts `createCR` with a single `set_state` change and then `crAction(id, "submit")`; shows the new CR id and a link to the page.
- [ ] **Step 4: `Flags.svelte`**: when a state toggle/save fails with 409 and text containing `change request required`, revert the toggle and open `CRDialog` with the attempted payload instead of showing the error.
- [ ] **Step 5: Gates**

Run: `cd web && npm run check && npm run build && cd .. && go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 6: Browser smoke** against `go run .` (log in as the bootstrap admin from B4).
  1. Open **Change requests** → Protected environments → tick "Require change approval" for `default / production`, approvals `1`, Save. Reload: it stays ticked.
  2. Open **Flags**, toggle a flag in `production`: the toggle reverts and the "create change request" dialog opens. Enter a title, Create. The dialog confirms the CR id.
  3. Open **Change requests**: the CR shows `in_review`. As the author (same user) there is no Approve button. Sign out, sign in as a second admin user: Approve → state `approved`.
  4. Click **Apply**: state `applied`; open Flags and see the flag enabled in `production`. Toggle a flag in `staging`: it saves directly.
  5. Create another CR, approve it, **Schedule** it 1 minute ahead: state `scheduled`. Wait: state becomes `applied` within about a minute. Check **Audit log** shows `cr.created … cr.applied`.
- [ ] **Step 7: Commit**

```bash
git add web
git commit -m "feat(cr): change requests page and flag-toggle dialog"
```

---

### Task 5: Documentation

**Files:**
- Modify: `docs/arc42.md`, `docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md`

- [ ] **Step 1: `docs/arc42.md`**: add a `changerequests.go` building-block row; a runtime section "Change request: create → review → apply" (the transition table, the version check, savepoint rollback, `Scheduler.AfterCommit`, scheduled apply and overdue-at-startup); crosscutting note on the `change request required` 409 and `withCRBypass` (CR apply and B9 actions only); ADR rows "version column + all-or-nothing apply" and "after-commit funcs on the scheduler"; glossary entries Change request, Protected environment, Bypass; the `OnChangeRequest` extension point; known ceilings (`ponytail:` ABA when a flag's state is cleared and recreated to the same version; 100 changes per request; non-user author id 0).
- [ ] **Step 2: Spec**: under `### B7` add the line `> **Status: IMPLEMENTED.**`.
- [ ] **Step 3: Full gate**: `go vet ./... && go test -race ./... && cd web && npm run check && npm run build`. Expected: PASS.
- [ ] **Step 4: Commit**

```bash
git add docs
git commit -m "docs: arc42 and spec status for B7 change requests"
```

---

## Contract deviations

1. **Scheduler after-commit funcs (additive to B6).** `scheduler.go` gains `func (s *Scheduler) AfterCommit(tx *sql.Tx, f func())` (per-tx registry guarded by a mutex), plus private `runAfterCommit(tx)` / `discardAfterCommit(tx)`. The job run loop calls `runAfterCommit` after a successful commit and `discardAfterCommit` on rollback. Non-scheduler callers use `Store.withTx`. Needed because the in-memory Store update for a scheduled `cr.apply` must follow the scheduler's own COMMIT. Add to the B6 "produces" block.
2. **JSON tags** on `Change`, `Approval`, `ChangeRequest` and `CRSettings` (snake_case, listed in Task 2 and Task 1); the index lists the structs without tags.
3. **Additions required by B10 / B9 (for the B7 "produces" block):** `func (s *Store) PutStateTx(ctx, tx *sql.Tx, env, key string, st State) error` and `ClearStateTx(ctx, tx, env, key) error` (PutState/ClearState wrap them via `withTx`); `func (s *Scheduler) AfterCommit(tx *sql.Tx, f func())`; `func (s *Store) withTx(ctx, fn func(tx *sql.Tx) error) error` (also exposed as `(a *App) withTx`); `func (s *Store) CRRequired(project, env string) bool`; `func (a *App) CreateChangeRequest(ctx, tx *sql.Tx, cr ChangeRequest) (ChangeRequest, error)` (replaces the Store-level method of the earlier draft; `cr.State` may be `""`/`draft` or `in_review`); `func (a *App) OnChangeRequest(fn func(ctx context.Context, tx *sql.Tx, cr ChangeRequest))` (called inside the tx on a transition to applied, rejected, cancelled, conflict or failed; register before `Handler()` serves). Also additive Store API: `CRSettings`, `PutCRSettings`, `GetChangeRequest`, `ChangeRequests`, `UpdateChangeRequest`, `CRAction`, `crNext`.
4. **Assumptions about earlier milestones to confirm in the index:** B5 seeded root roles are `admin` (all permissions), `editor` (has `state.write`, not `changerequest.approve`/`project.manage`), `viewer` (none). B4 sessions authenticate via the `bullship_session` cookie, `App` exposes `authz *Authz` and `sched *Scheduler`, and `Scheduler.Start` runs overdue jobs immediately at startup. `waitFor(t, d, cond)` is a shared test helper.
5. `delete` of an env or project now also removes its `cr_settings` rows (change in M1/B2 behavior, covered by `TestDeleteEnvDropsSettings`).
