# B9 Signals and Actions Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** An external system (typically Alertmanager) POSTs a JSON payload to a named, token-protected signal endpoint. Matching action sets then enable or disable flags as a service account, so an alert can flip a kill switch. Unleash gates this behind Enterprise.

**Architecture:** `signals.go` holds everything. Endpoints and action sets live in SQLite only, because they are off the evaluation read path. The signal handler stores the payload (last 100 per endpoint), flattens it to dot-paths, and runs each enabled action set on that endpoint whose `eval.Condition` filters match. The cooldown is claimed with one atomic `UPDATE`. Actions run through `Authz.Authorize` as the service account, under `withCRBypass`, with audit actor `action`. Every run is recorded in `action_runs`. After the action sets, the signal is handed to hooks registered with `App.OnSignal` (B10 safeguards).

**Tech Stack:** Go stdlib (`crypto/sha256`, `crypto/subtle`, `crypto/rand`), `modernc.org/sqlite` (existing), plain `testing`; Svelte 5 UI.

**Spec:** [docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md](../specs/2026-10-20-beyond-unleash-oss-design.md) §6 B9 and §7 call 4. Contract: [milestones index](2026-10-20-milestones-index.md) "B9: produces".

**Precondition:** Every earlier row of the index (M1, B1–B8, M2–M4) has merged. In particular: `migrations`/`migrate` (B2), `Auth.Require`, `doAs`, `testAdminToken` (M2), `Authz.CreateServiceAccount`, `Authz.Authorize`, `Principal`, `Permission` (B4/B5), `recordEvent`, `Store.Events`, `Event.ActorType` (M4/B6), `withCRBypass`, `Store.PutState` (B7).

## Global Constraints

- No new Go dependencies.
- Signal endpoint keys and action-set keys match `^[a-z0-9._-]{1,64}$` (`validKey`).
- Signal body: JSON object, at most 64 KiB (`64 << 10` bytes). Last 100 payloads kept per endpoint.
- Endpoint token: `bs_sig_` + 32 random bytes hex. Stored as SHA-256 hex only. Returned exactly once, in the response to the PUT that creates the endpoint. Compared with `subtle.ConstantTimeCompare`.
- Action types: `enable_flag` and `disable_flag` only. Actions run in list order.
- Action sets bypass change requests (spec §7 call 4). Management routes are admin-only, so only an admin can create a set.
- Every action execution writes an audit event with `actor_type=action`.
- Errors come from the sentinels (`ErrInvalid`, `ErrNotFound`, `ErrConflict`, `ErrUnauthorized`, `ErrForbidden`) via `reply`. Plain-text bodies.
- Each schema change is one appended element of `migrations`.
- Known ceilings get a `ponytail:` comment.

## Review Focus

1. A wrong, missing or other-endpoint token, an unknown endpoint, and the admin token on the signal route all give the same 401 (no endpoint enumeration). Test in Task 2.
2. Oversized body, invalid JSON, and non-object JSON (`[]`, `3`, `null`) give 400 and store nothing. Test in Task 2.
3. An alert storm: 20 concurrent identical signals against a cooldown fire the set exactly once, and a disabled set never fires. Test in Task 3 under `-race`.
4. An action that fails (service account lacks permission, flag or env deleted) is recorded as a failed run, the remaining actions still run, and the signal still answers 202. Test in Task 3.
5. Deleting a signal endpoint that action sets still use gives 409, and a payload with nested arrays flattens to indexed paths. Tests in Tasks 1 and 3.

---

### Task 1: Flatten and filter matching

**Files:**
- Create: `signals.go`, `testdata/alertmanager.json`
- Test: `signals_test.go`

**Interfaces:**
- Consumes: `eval.Condition`, `eval.Rule`, `eval.Flag` (package `eval`, M2).
- Produces:
  - `func flatten(v any) map[string]any`: nested objects join keys with `.`, arrays use the index (`alerts.0.labels.service`). Leaves keep their decoded type (`string`, `float64`, `bool`, `nil`). Empty objects and arrays and a scalar root produce no entries.
  - `func filtersMatch(filters []eval.Condition, payload map[string]any) bool`: AND of all filters against `flatten(payload)`; empty filters match everything. Built on `eval.Flag{Enabled: true, Default: false, Rules: []eval.Rule{{Conditions: filters, Value: true}}}.Evaluate(...)` so no exported matcher is needed from `eval`.

- [ ] **Step 1: Write the fixture** `testdata/alertmanager.json`: an Alertmanager v4 webhook with `"version":"4"`, `"status":"firing"`, `"receiver":"bullship"`, `"groupLabels":{"alertname":"HighErrorRate"}`, `"commonLabels":{"alertname":"HighErrorRate","severity":"critical","service":"checkout"}`, `"commonAnnotations":{"summary":"5xx ratio above 5%"}`, `"externalURL":"http://alertmanager:9093"`, and `"alerts"` holding one alert (`status firing`, same labels, `startsAt "2026-10-20T10:00:00Z"`, `endsAt "0001-01-01T00:00:00Z"`, `fingerprint "a1b2c3"`).

- [ ] **Step 2: Write the failing tests** in `signals_test.go`

```go
func loadAlert(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile("testdata/alertmanager.json")
	if err != nil { t.Fatal(err) }
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil { t.Fatal(err) }
	return m
}

func TestFlatten(t *testing.T) {
	got := flatten(loadAlert(t))
	want := map[string]any{
		"status": "firing", "commonLabels.severity": "critical",
		"alerts.0.labels.service": "checkout", "alerts.0.fingerprint": "a1b2c3",
	}
	for k, v := range want {
		if got[k] != v { t.Errorf("flatten[%q] = %v, want %v", k, got[k], v) }
	}
	if _, ok := got["alerts"]; ok { t.Error("intermediate path must not be a key") }
	if n := len(flatten(map[string]any{"a": map[string]any{}, "b": []any{}})); n != 0 { t.Errorf("empty containers produced %d entries", n) }
	if got := flatten(map[string]any{"a": []any{1.0, []any{"x"}}}); got["a.0"] != 1.0 || got["a.1.0"] != "x" { t.Errorf("nested arrays: %v", got) }
}

func TestFiltersMatch(t *testing.T) {
	p := loadAlert(t)
	c := func(attr, op string, v any) eval.Condition { return eval.Condition{Attr: attr, Op: op, Value: v} }
	cases := []struct {
		name    string
		filters []eval.Condition
		want    bool
	}{
		{"empty matches all", nil, true},
		{"status eq", []eval.Condition{c("status", "eq", "firing")}, true},
		{"AND, one fails", []eval.Condition{c("status", "eq", "firing"), c("commonLabels.severity", "eq", "warning")}, false},
		{"indexed path", []eval.Condition{c("alerts.0.labels.service", "in", []any{"checkout", "cart"})}, true},
		{"contains", []eval.Condition{c("commonAnnotations.summary", "contains", "5xx")}, true},
		{"missing path", []eval.Condition{c("alerts.1.status", "eq", "firing")}, false},
	}
	for _, tc := range cases {
		if got := filtersMatch(tc.filters, p); got != tc.want { t.Errorf("%s: got %v, want %v", tc.name, got, tc.want) }
	}
}
```

- [ ] **Step 3: Run to verify failure**

Run: `go test -run 'TestFlatten|TestFiltersMatch' ./...`
Expected: FAIL (`undefined: flatten`).

- [ ] **Step 4: Implement `flatten` and `filtersMatch`** in `signals.go` per the Interfaces block. `flatten` recurses over `map[string]any` and `[]any` and writes leaves into one map.

- [ ] **Step 5: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add signals.go signals_test.go testdata/alertmanager.json
git commit -m "feat(signals): flatten payloads and match eval conditions"
```

---

### Task 2: Endpoints, ingest, retention, OnSignal

**Files:**
- Modify: `migrate.go` (append one migration), `app.go` (App fields, route registration in `Handler`), `signals.go`
- Test: `signals_test.go`

**Interfaces:**
- Consumes: `validKey`, `reply`, `ErrInvalid/ErrNotFound/ErrUnauthorized`, `recordEvent`, `a.auth.Require(KeyAdmin)`, `principalFrom`, `Principal.RootRole`, `Principal.KeyType`.
- Produces (contract):
  - `type SignalEndpoint struct { Key string \`json:"key"\`; Name string \`json:"name"\`; CreatedAt time.Time \`json:"created_at"\` }` (json tags added; fields as in the index)
  - `func (a *App) OnSignal(fn func(ctx context.Context, endpoint string, payload map[string]any))`
- Produces (private):
  - Migration: `signal_endpoints(key TEXT PRIMARY KEY, name TEXT NOT NULL, token_hash TEXT NOT NULL, created_at INTEGER NOT NULL)`; `signals(id INTEGER PRIMARY KEY AUTOINCREMENT, endpoint TEXT NOT NULL, received_at INTEGER NOT NULL, payload TEXT NOT NULL)` plus index on `(endpoint, id)`.
  - `type SignalRecord struct { ID int64 \`json:"id"\`; ReceivedAt time.Time \`json:"received_at"\`; Payload json.RawMessage \`json:"payload"\` }`
  - `func (a *App) PutSignalEndpoint(ctx context.Context, e SignalEndpoint) (token string, err error)`: creates (returns a fresh token) or renames (returns `""`). Audit event `signal_endpoint.put`.
  - `func (a *App) DeleteSignalEndpoint(ctx context.Context, key string) error`: `ErrNotFound` if absent; deletes its signals; audit `signal_endpoint.deleted` with `Before` = the endpoint JSON (`{"key","name"}`; B6 requires `Before` on `.deleted`/`.updated`; use `json.RawMessage("null")` when there is no prior object, e.g. on create). (Task 3 adds the 409 check.)
  - `func (a *App) SignalEndpoints() ([]SignalEndpoint, error)`, `func (a *App) Signals(endpoint string, limit int) ([]SignalRecord, error)` (newest first; `ErrNotFound` for an unknown endpoint)
  - `func (a *App) recordSignal(ctx context.Context, endpoint string, raw []byte) (int64, error)`: inserts, then deletes rows beyond the newest 100 for that endpoint, in one tx.
  - `func (a *App) endpointTokenOK(key, token string) bool`
  - `func isAdmin(p Principal) bool`: `p.RootRole == "admin" || (p.Kind == "apikey" && p.KeyType == KeyAdmin)`.
  - `func (a *App) registerSignalRoutes(mux *http.ServeMux)`, called from `Handler`. `POST /api/signals/{endpoint}` is registered **without** `Require`. All other routes use `a.auth.Require(KeyAdmin)` and, inside the handler, `isAdmin` (else `ErrForbidden`).
  - App gains `sigMu sync.Mutex; sigHooks []func(context.Context, string, map[string]any)`.

- [ ] **Step 1: Write the failing tests**

```go
func TestSignalEndpointTokenShownOnce(t *testing.T) {
	_, srv := newTestApp(t)
	code, body := do(t, srv, "PUT", "/api/signal-endpoints/alertmanager", `{"name":"Alertmanager"}`)
	if code != 200 { t.Fatalf("create: %d %s", code, body) }
	var created struct{ Key, Token string }
	json.Unmarshal([]byte(body), &created)
	if !strings.HasPrefix(created.Token, "bs_sig_") || len(created.Token) != len("bs_sig_")+64 { t.Fatalf("token = %q", created.Token) }
	_, again := do(t, srv, "PUT", "/api/signal-endpoints/alertmanager", `{"name":"AM renamed"}`)
	if strings.Contains(again, "token") { t.Fatalf("rename leaked a token: %s", again) }
	_, list := do(t, srv, "GET", "/api/signal-endpoints", "")
	if strings.Contains(list, created.Token) || strings.Contains(list, "token_hash") || !strings.Contains(list, "AM renamed") { t.Fatalf("list = %s", list) }
	if code, _ := do(t, srv, "PUT", "/api/signal-endpoints/Bad_Key", `{"name":"x"}`); code != 400 { t.Fatalf("bad key: %d", code) }
}

func TestSignalAuthIsUniform401(t *testing.T) {
	_, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	other := mkEndpoint(t, srv, "other")
	for name, c := range map[string]struct{ path, token string }{
		"no token":      {"/api/signals/alertmanager", ""},
		"wrong token":   {"/api/signals/alertmanager", "bs_sig_nope"},
		"other's token": {"/api/signals/alertmanager", other},
		"unknown ep":    {"/api/signals/ghost", tok},
		"admin token":   {"/api/signals/alertmanager", testAdminToken},
	} {
		if code, _ := doAs(t, srv, c.token, "POST", c.path, `{}`); code != 401 { t.Errorf("%s: %d, want 401", name, code) }
	}
	if code, _ := doAs(t, srv, tok, "POST", "/api/signals/alertmanager", `{}`); code != 202 { t.Fatalf("valid: %d", code) }
}

func TestSignalBodyRules(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	big := `{"pad":"` + strings.Repeat("x", 64<<10) + `"}`
	for name, body := range map[string]string{"oversized": big, "invalid": `{`, "array": `[]`, "scalar": `3`, "null": `null`} {
		if code, _ := doAs(t, srv, tok, "POST", "/api/signals/alertmanager", body); code != 400 { t.Errorf("%s: %d, want 400", name, code) }
	}
	if recs, _ := a.Signals("alertmanager", 100); len(recs) != 0 { t.Fatalf("rejected bodies stored: %d", len(recs)) }
}

func TestSignalRetentionKeepsLast100(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	for i := 0; i < 105; i++ {
		doAs(t, srv, tok, "POST", "/api/signals/alertmanager", fmt.Sprintf(`{"n":%d}`, i))
	}
	recs, _ := a.Signals("alertmanager", 500)
	if len(recs) != 100 || string(recs[0].Payload) != `{"n":104}` || string(recs[99].Payload) != `{"n":5}` { t.Fatalf("got %d, first %s", len(recs), recs[0].Payload) }
	_, body := do(t, srv, "GET", "/api/signal-endpoints/alertmanager/signals", "")
	if !strings.Contains(body, `"n":104`) { t.Fatalf("route body = %s", body) }
}

func TestOnSignalHookReceivesPayload(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	var gotEp string; var got map[string]any
	a.OnSignal(func(_ context.Context, ep string, p map[string]any) { gotEp, got = ep, p })
	doAs(t, srv, tok, "POST", "/api/signals/alertmanager", `{"status":"firing"}`)
	if gotEp != "alertmanager" || got["status"] != "firing" { t.Fatalf("hook got %q %v", gotEp, got) }
}

func TestDeleteSignalEndpoint(t *testing.T) {
	_, srv := newTestApp(t)
	mkEndpoint(t, srv, "alertmanager")
	if code, _ := do(t, srv, "DELETE", "/api/signal-endpoints/alertmanager", ""); code != 204 && code != 200 { t.Fatalf("delete: %d", code) }
	if code, _ := do(t, srv, "DELETE", "/api/signal-endpoints/alertmanager", ""); code != 404 { t.Fatalf("again: %d", code) }
}
```

Private test helper in `signals_test.go`: `func mkEndpoint(t *testing.T, srv *httptest.Server, key string) string` does `PUT /api/signal-endpoints/{key}` with `{"name":"<key>"}` and returns the token.

Also add `TestSignalManagementIsAdminOnly`: a non-admin principal (a `viewer` service-account token from `a.authz`, B4) gets 403 on `GET /api/signal-endpoints` and on `PUT /api/signal-endpoints/x`. Use the same token-minting call B4's tests use for `POST /api/service-accounts/{id}/tokens`.

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'Signal' ./...`
Expected: FAIL (routes 404, `OnSignal` undefined).

- [ ] **Step 3: Append the migration** to `migrations` in `migrate.go` and implement the store methods and `isAdmin` in `signals.go` per the Interfaces block. Token = `"bs_sig_" + hex(32 crypto/rand bytes)`; store `hex(sha256(token))`.

- [ ] **Step 4: Implement the handlers and `registerSignalRoutes`.**
  - `POST /api/signals/{endpoint}`: read the body through `http.MaxBytesReader(w, r.Body, 64<<10)`. Over the cap, invalid JSON, or a non-object all return `fmt.Errorf("%w: ...", ErrInvalid)`. Check the token (`Authorization: Bearer`) **before** reading the body, and return `ErrUnauthorized` for every failure mode. `recordSignal`, then call every `sigHooks` entry in registration order with `context.WithoutCancel(r.Context())`, then reply `202` with `{"signal": <id>}`. Task 3 extends the response.
  - Management routes per the Interfaces block. `PUT` body is `{"name": ...}`. The response on create is `{"key","name","created_at","token"}`.
  - `OnSignal` appends under `sigMu`; the handler copies the slice under the lock before iterating.

- [ ] **Step 5: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add signals.go signals_test.go migrate.go app.go
git commit -m "feat(signals): token-protected signal endpoints with 100-payload retention and OnSignal hooks"
```

---

### Task 3: Action sets, execution, cooldown, runs

**Files:**
- Modify: `migrate.go` (append one migration), `signals.go`
- Test: `signals_test.go`

**Interfaces:**
- Consumes: Task 1 `filtersMatch`; Task 2 `recordSignal`, handler, `isAdmin`; `Authz.Authorize(p, perm, project, env)`; `Authz.CreateServiceAccount`; `Store.List(project)`, `Store.PutState`, `Store.Get`; `withCRBypass`, `withPrincipal`; `recordEvent`; `Permission` value `"state.write"`.
- Produces (contract):
  - `type Action struct { Type string \`json:"type"\`; Project string \`json:"project"\`; Env string \`json:"env"\`; Flag string \`json:"flag"\` }`
  - `type ActionSet struct { Key, Name, Endpoint string; Filters []eval.Condition; Actions []Action; ServiceAccountID int64; CooldownSeconds int; Enabled bool; LastFiredAt *time.Time }` with snake_case json tags (`key name endpoint filters actions service_account_id cooldown_seconds enabled last_fired_at`)
- Produces (private):
  - Migration: `action_sets(key PK, name, endpoint, filters TEXT JSON, actions TEXT JSON, service_account_id INTEGER, cooldown_seconds INTEGER, enabled INTEGER, last_fired_at INTEGER NULL)`; `action_runs(id INTEGER PK AUTOINCREMENT, action_set TEXT, at INTEGER, signal_id INTEGER, status TEXT, results TEXT JSON)`; index on `(action_set, id)`.
  - `type ActionResult struct { Action Action \`json:"action"\`; Changed bool \`json:"changed"\`; Error string \`json:"error,omitempty"\` }`
  - `type ActionRun struct { ID int64; ActionSet string; At time.Time; SignalID int64; Status string /* ok|failed */; Results []ActionResult }` with snake_case json tags
  - `func (a *App) PutActionSet(ctx context.Context, s ActionSet) error`: validates, preserves `LastFiredAt`, audit `action_set.put`.
  - `func (a *App) DeleteActionSet(ctx context.Context, key string) error`; audit `action_set.deleted` with `Before` = the old set JSON. `PutActionSet` audits `action_set.put` with `Before` = old set JSON or `null`.
  - `func (a *App) ActionSets() ([]ActionSet, error)`, `func (a *App) ActionRuns(setKey string, limit int) ([]ActionRun, error)` (newest first)
  - `func (a *App) runActionSets(ctx context.Context, endpoint string, signalID int64, payload map[string]any) []string`: returns the keys of the sets that fired. Called by the signal handler after `recordSignal` and **before** the hooks. The 202 response becomes `{"signal": id, "fired": [...]}`.
  - `func (a *App) claimCooldown(key string, cooldown int, now time.Time) bool`: one `UPDATE action_sets SET last_fired_at=? WHERE key=? AND (last_fired_at IS NULL OR last_fired_at <= ?)` (cutoff `now - cooldown`), where `RowsAffected()==1` means claimed.
  - `func (a *App) execAction(ctx context.Context, p Principal, ac Action) (changed bool, err error)`
  - `func withActionActor(ctx context.Context, setKey, setName string) context.Context` and `func actionFrom(ctx context.Context) (key, name string, ok bool)`
  - Time comes from `a.now` (B6: `App.now func() time.Time`, default `time.Now`); tests replace it. No new App time field.
  - Route handlers: `GET /api/action-sets`, `PUT|DELETE /api/action-sets/{key}`, `GET /api/action-sets/{key}/runs` (admin-only like Task 2).

Behaviour pinned by this task:
- Validation (`ErrInvalid`): key; endpoint exists; at least one action; every `Type` is `enable_flag` or `disable_flag`; project, env and flag are non-empty; `CooldownSeconds >= 0`; the service account exists and `Authorize(saPrincipal, "state.write", project, env)` passes for every action. An unauthorized account is therefore rejected at PUT, and still re-checked on every run.
- `execAction`: `Authorize` as the service account → find the flag in `Store.List(project)` (`ErrNotFound` if missing from that project or env) → if `Enabled` already equals the target return `changed=false` without a write → otherwise `PutState` with `Enabled` flipped. The ctx carries `withCRBypass(withPrincipal(ctx, saPrincipal))` and `withActionActor`.
- Service-account principal: `Principal{Kind: "service_account", ID: strconv.FormatInt(sa.ID, 10), Name: sa.Name, ServiceAccountID: sa.ID, RootRole: sa.RootRole}`, obtained from `a.authz.ServiceAccount(id)` (see Contract deviations).
- Run recording: each action runs even if an earlier one failed. After the loop, one tx inserts the `action_runs` row (`failed` if any result has an error) and an audit event `Type: "action.run"`, `Data: {"set","signal","status","results"}`, with actor `action`/set key.
- A set that is cooldown-suppressed or disabled records nothing. `ponytail:` action_runs are never pruned; listing is capped at 100.

- [ ] **Step 1: Write the failing tests**

```go
func seedKillSwitch(t *testing.T, a *App, srv *httptest.Server, saRole string) (saID int64) {
	t.Helper()
	put(t, srv, "/api/environments/production", `{"name":"Production"}`)
	put(t, srv, "/api/flags/kill-switch", `{"description":"stop the world"}`)
	put(t, srv, "/api/environments/production/flags/kill-switch", `{"enabled":true,"default":true,"rules":[]}`)
	sa, err := a.authz.CreateServiceAccount(context.Background(), "killswitch-bot", saRole)
	if err != nil { t.Fatal(err) }
	return sa.ID
}

func actionSetBody(saID int64, cooldown int) string {
	return fmt.Sprintf(`{"name":"Kill checkout","endpoint":"alertmanager","enabled":true,"cooldown_seconds":%d,"service_account_id":%d,
	 "filters":[{"attr":"status","op":"eq","value":"firing"},{"attr":"commonLabels.severity","op":"eq","value":"critical"}],
	 "actions":[{"type":"disable_flag","project":"default","env":"production","flag":"kill-switch"}]}`, cooldown, saID)
}

func alertJSON(t *testing.T) string { raw, _ := os.ReadFile("testdata/alertmanager.json"); return string(raw) }

func TestAlertmanagerSignalFlipsKillSwitch(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/action-sets/kill-checkout", actionSetBody(sa, 0))

	code, body := doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alertJSON(t))
	if code != 202 || !strings.Contains(body, `"fired":["kill-checkout"]`) { t.Fatalf("%d %s", code, body) }
	if f, _ := a.store.Get("production", "kill-switch"); f.Enabled { t.Fatal("kill-switch still enabled") }

	_, runs := do(t, srv, "GET", "/api/action-sets/kill-checkout/runs", "")
	if !strings.Contains(runs, `"status":"ok"`) || !strings.Contains(runs, `"changed":true`) { t.Fatalf("runs = %s", runs)}

	evs, _ := a.store.Events(EventQuery{Limit: 50})
	var runEv, stateEv bool
	for _, e := range evs {
		if e.ActorType == "action" && e.ActorID == "kill-checkout" {
			runEv = runEv || e.Type == "action.run"
			stateEv = stateEv || e.Flag == "kill-switch"
		}
	}
	if !runEv || !stateEv { t.Fatalf("audit: run=%v state=%v", runEv, stateEv) }
}

func TestActionSetFilterMismatchAndDisabled(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/action-sets/kill-checkout", actionSetBody(sa, 0))
	resolved := strings.Replace(alertJSON(t), `"status": "firing"`, `"status": "resolved"`, 1)
	doAs(t, srv, tok, "POST", "/api/signals/alertmanager", resolved)
	if f, _ := a.store.Get("production", "kill-switch"); !f.Enabled { t.Fatal("filter mismatch fired") }
	put(t, srv, "/api/action-sets/kill-checkout", strings.Replace(actionSetBody(sa, 0), `"enabled":true`, `"enabled":false`, 1))
	doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alertJSON(t))
	if f, _ := a.store.Get("production", "kill-switch"); !f.Enabled { t.Fatal("disabled set fired") }
}

func TestCooldownFiresOnceUnderConcurrency(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/action-sets/kill-checkout", actionSetBody(sa, 60))
	now := time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return now }
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alertJSON(t)) }()
	}
	wg.Wait()
	runs, _ := a.ActionRuns("kill-checkout", 100)
	if len(runs) != 1 { t.Fatalf("runs = %d, want 1", len(runs)) }
	a.now = func() time.Time { return now.Add(61 * time.Second) }
	doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alertJSON(t))
	if runs, _ = a.ActionRuns("kill-checkout", 100); len(runs) != 2 { t.Fatalf("after cooldown runs = %d, want 2", len(runs)) }
}

func TestFailedActionIsRecordedAndOthersStillRun(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	viewer, _ := a.authz.CreateServiceAccount(context.Background(), "viewer-bot", "viewer")
	// Bypass PUT validation to simulate a service account whose permission was revoked after creation.
	_, err := a.db.Exec(`INSERT INTO action_sets(key,name,endpoint,filters,actions,service_account_id,cooldown_seconds,enabled)
	  VALUES('revoked','r','alertmanager','[]','[{"type":"disable_flag","project":"default","env":"production","flag":"kill-switch"}]',?,0,1)`, viewer.ID)
	if err != nil { t.Fatal(err) }
	two := `{"name":"two","endpoint":"alertmanager","enabled":true,"service_account_id":` + strconv.FormatInt(sa, 10) + `,"filters":[],"actions":[
	 {"type":"disable_flag","project":"default","env":"production","flag":"ghost"},
	 {"type":"disable_flag","project":"default","env":"production","flag":"kill-switch"}]}`
	put(t, srv, "/api/action-sets/two", two)

	if code, _ := doAs(t, srv, tok, "POST", "/api/signals/alertmanager", `{"x":1}`); code != 202 { t.Fatalf("signal: %d", code) }
	if f, _ := a.store.Get("production", "kill-switch"); f.Enabled { t.Fatal("second action did not run after first failed") }
	r, _ := a.ActionRuns("revoked", 10)
	if len(r) != 1 || r[0].Status != "failed" || !strings.Contains(r[0].Results[0].Error, "forbidden") { t.Fatalf("revoked run = %+v", r) }
	r, _ = a.ActionRuns("two", 10)
	if r[0].Status != "failed" || r[0].Results[0].Error == "" || r[0].Results[1].Error != "" { t.Fatalf("two run = %+v", r) }
}

func TestNoopWhenAlreadyInTargetState(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/environments/production/flags/kill-switch", `{"enabled":false,"default":true,"rules":[]}`)
	put(t, srv, "/api/action-sets/kill-checkout", actionSetBody(sa, 0))
	doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alertJSON(t))
	r, _ := a.ActionRuns("kill-checkout", 10)
	if len(r) != 1 || r[0].Status != "ok" || r[0].Results[0].Changed { t.Fatalf("run = %+v", r) }
}

func TestActionSetValidation(t *testing.T) {
	a, srv := newTestApp(t)
	mkEndpoint(t, srv, "alertmanager")
	admin := seedKillSwitch(t, a, srv, "admin")
	viewer, _ := a.authz.CreateServiceAccount(context.Background(), "viewer-bot", "viewer")
	ok := actionSetBody(admin, 0)
	for name, body := range map[string]string{
		"unknown endpoint": strings.Replace(ok, `"alertmanager"`, `"ghost"`, 1),
		"no actions":       strings.Replace(ok, `"actions":[`, `"actions":[],"x":[`, 1),
		"bad type":         strings.Replace(ok, "disable_flag", "delete_flag", 1),
		"negative cooldown": actionSetBody(admin, -1),
		"unknown account":  actionSetBody(99999, 0),
		"account lacks state.write": actionSetBody(viewer.ID, 0),
	} {
		if code, _ := do(t, srv, "PUT", "/api/action-sets/s", body); code != 400 { t.Errorf("%s: %d, want 400", name, code) }
	}
	if code, _ := do(t, srv, "PUT", "/api/action-sets/Bad_Key", ok); code != 400 { t.Errorf("bad key: %d", code) }
}

func TestDeleteEndpointWithActionSetsConflicts(t *testing.T) {
	a, srv := newTestApp(t)
	mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/action-sets/kill-checkout", actionSetBody(sa, 0))
	if code, _ := do(t, srv, "DELETE", "/api/signal-endpoints/alertmanager", ""); code != 409 { t.Fatalf("got %d, want 409", code) }
	do(t, srv, "DELETE", "/api/action-sets/kill-checkout", "")
	if code, _ := do(t, srv, "DELETE", "/api/signal-endpoints/alertmanager", ""); code/100 != 2 { t.Fatalf("after set delete: %d", code) }
}
```

Also in this step, add a PUT-preserves-`last_fired_at` assertion to `TestCooldownFiresOnceUnderConcurrency` (re-PUT the set, then `GET /api/action-sets` shows a non-null `last_fired_at`).

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'Alertmanager|ActionSet|Cooldown|FailedAction|Noop|DeleteEndpointWith' ./...`
Expected: FAIL (`/api/action-sets` 404, `a.ActionRuns` undefined).

- [ ] **Step 3: Append the migration, then implement `PutActionSet`, `DeleteActionSet`, `ActionSets`, `ActionRuns`** per the Interfaces and Behaviour blocks. Extend `DeleteSignalEndpoint` to return `ErrConflict` when `action_sets` references the endpoint.

- [ ] **Step 4: Implement `claimCooldown`, `execAction`, `runActionSets`, `withActionActor`/`actionFrom`.** Use `a.now()` for the cooldown clock. In `runActionSets`, load enabled sets for the endpoint, skip on `!filtersMatch`, skip on `!claimCooldown`, then execute the actions in order. Wire it into the signal handler between `recordSignal` and the hooks.

- [ ] **Step 5: Add the four routes** in `registerSignalRoutes` with the admin gate and JSON bodies as in the tests.

- [ ] **Step 6: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS.

- [ ] **Step 7: Commit**

```bash
git add signals.go signals_test.go migrate.go app.go
git commit -m "feat(signals): action sets with cooldown, service-account authz, CR bypass and audited runs"
```

---

### Task 4: Signals page

**Files:**
- Create: `web/src/pages/Signals.svelte`
- Modify: `web/src/api.ts` (typed wrappers), `web/src/App.svelte` (menu entry "Signals", same pattern as the other pages)

**Interfaces:**
- Consumes: Task 2 and 3 routes; `GET /api/service-accounts` (B4) for the account picker; `GET /api/projects`, `GET /api/environments`, `GET /api/flags` for the action pickers.
- Produces: `api.ts` types `SignalEndpoint`, `SignalRecord`, `ActionSet`, `ActionRun` mirroring the Go JSON, and `signalEndpoints.list/put/del/signals`, `actionSets.list/put/del/runs` following the existing wrapper style.

- [ ] **Step 1: Add the types and wrappers to `api.ts`.**

- [ ] **Step 2: Build `Signals.svelte`** as three sections:
  - **Endpoints:** a table (key, name, created) with a create form. After creating, show a one-time banner with the token, the full URL `${location.origin}/api/signals/<key>`, and a copy button. A "Recent payloads" button opens a list of the last 100, newest first, each as collapsible pretty-printed JSON.
  - **Action sets:** a table (name, endpoint, enabled, cooldown, last fired) plus an editor with filter rows (attr text, op select `eq neq in contains gt lt`, value text; `in` takes a comma list), action rows (type select, project/env/flag pickers), service-account select, cooldown number, enabled checkbox, and a Runs button.
  - **Runs:** a table (time, status badge, signal id, per-action result with error text).

- [ ] **Step 3: Add the menu entry in `App.svelte`.**

- [ ] **Step 4: Gate**

Run: `cd web && npm run check && npm run build`
Expected: both exit 0.

- [ ] **Step 5: Browser smoke** with `go run .` (use `BULLSHIP_ADMIN_TOKEN` as in M2) and open `http://localhost:8080`:
  1. Open **Signals**, create endpoint `alertmanager`. The token banner shows `bs_sig_…`. Reload the page: the token is gone.
  2. Create a service account in Service accounts (admin role). Create a flag `kill-switch` enabled in production.
  3. Create action set `kill-checkout`: endpoint `alertmanager`, filter `status eq firing`, action `disable_flag` default/production/kill-switch, cooldown 60, enabled.
  4. In a terminal: `curl -s -XPOST localhost:8080/api/signals/alertmanager -H "Authorization: Bearer <token>" -d @testdata/alertmanager.json`. The response contains `"fired":["kill-checkout"]`.
  5. Flags shows `kill-switch` OFF in production. Runs for `kill-checkout` shows one `ok` row. The Audit log shows `action.run` with actor type `action`. "Recent payloads" lists the payload.
  6. Repeat the curl: the response has `"fired":[]` (cooldown).

- [ ] **Step 6: Commit**

```bash
git add web/src/api.ts web/src/pages/Signals.svelte web/src/App.svelte
git commit -m "feat(ui): signals page with endpoints, action sets and runs"
```

---

### Task 5: Docs

**Files:**
- Modify: `docs/arc42.md`, `docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md`

- [ ] **Step 1: Update `docs/arc42.md`.**
  - Building blocks: `signals.go` (endpoints, action sets, `OnSignal`).
  - Runtime: "Signal → action" sequence (token check → store payload → filters → cooldown claim → Authorize as service account → `PutState` under CR bypass → run + audit → hooks).
  - Crosscutting: audit actor `action`; endpoint tokens hashed; the signal route is the only `/api` route outside `Require`.
  - ADR rows: action sets bypass change requests (admin-only creation); cooldown is claimed atomically in SQLite; B10 safeguards hook in via `OnSignal`.
  - Glossary: signal endpoint, action set, action run.

- [ ] **Step 2: Flip the status** of §6 B9 in the spec to "implemented".

- [ ] **Step 3: Gate**

Run: `go vet ./... && go test -race ./...`
Expected: PASS.

- [ ] **Step 4: Commit**

```bash
git add docs/arc42.md docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md
git commit -m "docs: B9 signals and actions in arc42; mark spec implemented"
```

---

## Contract deviations

1. **B4 must add `func (z *Authz) ServiceAccount(id int64) (ServiceAccount, bool)`** (read from its in-memory/DB state). B9 needs it to build the executing principal; the index has only `CreateServiceAccount`.
2. **App field name:** B6's broadcast confirms `App.authz`, `App.now`; no deviation. (`signalNow` was dropped in favour of `a.now`.)
3. **M4 `recordEvent` must honour an action actor:** when `actionFrom(ctx)` (defined in `signals.go`, signature `func actionFrom(ctx context.Context) (key, name string, ok bool)`) returns `ok`, set `ActorType="action"`, `ActorID=key`, `ActorName=name`, taking precedence over `principalFrom`. Without this, the `PutState` events written during an action would show `service_account`.
4. `SignalEndpoint`, `Action` and `ActionSet` gain `json` tags (field names and types unchanged).
5. `POST /api/signals/{endpoint}` is the one `/api` route that must be registered outside `Auth.Require` (it authenticates with its own token); M2's middleware wiring must not wrap it globally.
