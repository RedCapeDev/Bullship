# M1 Flags & Environments Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A team creates a flag once and toggles it independently per environment (`production`, `staging`, ...), through the API and the Flags/Environments UI pages.

**Architecture:** The flat `flags` table becomes a global definition (`flags`) plus per-environment state (`flag_env`) and an `environments` table. `main.go` splits into one file per area (`config.go`, `app.go`, `db.go`, `errors.go`, `store.go`, `api_flags.go`, `api_envs.go`). `Store` keeps `defs`, `envs`, `state` maps under one `RWMutex`; reads never touch SQLite; writes go SQLite first, memory second. `Store.Get(env, key)` merges definition and state into the existing `Flag`, so `eval.go` is untouched.

**Tech Stack:** Go stdlib (`net/http` 1.22+ mux patterns), `modernc.org/sqlite` (existing), plain `testing` + `net/http/httptest`; Svelte 5 runes + TypeScript (existing).

**Spec:** [docs/milestone-1-flags-environments.md](../../milestone-1-flags-environments.md); names follow the [milestones index](2026-10-20-milestones-index.md) "M1: produces".

## Global Constraints

- Keys (`flag`, `env`) match `^[a-z0-9._-]{1,64}$`, else 400. Unknown env or flag gives 404.
- Request bodies capped at 1 MiB. No authentication in this milestone.
- A flag without stored state in an environment is `enabled=false`, `default=false`, `rules=[]` (evaluates to `false`, reason `disabled`).
- Omitted `default` becomes `false`; omitted `rules` becomes `[]`.
- At least one environment always exists; deleting the last one gives 409.
- Deleting an environment or a flag deletes its `flag_env` rows. State is writable only for an existing flag **and** existing environment.
- Write order: SQLite first, in-memory map only after success.
- `rules` stays JSON text in SQLite. `flags.enabled/def/rules` columns stay but are never read.
- Seed runs only when `environments` is empty, in one transaction: insert `production`, copy every `flags` row into `flag_env` for `production`.
- `eval.go` and `eval_test.go` do not change. `/api/evaluate*` and `GET /api/flags/{key}` are removed (no alias).
- Env vars: `BULLSHIP_DB` (default `bullship.db`), `BULLSHIP_ADDR` (default `:8080`).
- Errors are plain text via `http.Error`; status comes only from `ErrInvalid`/`ErrNotFound`/`ErrConflict` (else 500).
- Every `Store` write method takes `ctx context.Context` first (unused until M4). Known ceilings get a `ponytail:` comment.
- Gates per task: `go vet ./... && go test -race ./...`; UI tasks add `cd web && npm run check && npm run build`. `go:embed all:web/dist` needs `web/dist/` to exist (it holds a tracked `.gitkeep`); run `cd web && npm run build` once before the first Go run if the directory is missing.

## Review Focus

1. Re-`PUT /api/flags/{key}` (description edit) must not wipe per-environment state, and `PUT /api/environments/{env}` (rename) must not wipe that env's state. Tests in Tasks 3 and 4.
2. Deleting a flag then recreating it with the same key must start with no state (no resurrection from `flag_env` or memory). Task 3.
3. Restart must not re-seed: after the operator deletes `production` and keeps `staging`, reopening the DB must not bring `production` back. Task 2.
4. Malformed JSON, a non-object evaluate context, and a body over 1 MiB give 400, never 500 or a panic; an empty body is valid for evaluate and for `PUT /api/environments/{env}`. Tasks 1 and 5.
5. The UI toggle must flip only `enabled` and preserve `default` and `rules` set through the API. Task 6 (manual smoke, plus `setEnabled` is the only place that builds the body).

---

### Task 1: Errors and config

**Files:**
- Create: `errors.go`, `config.go`
- Modify: `main.go` (delete its `reply` func only; callers keep working with the new one)
- Test: `errors_test.go`, `config_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces: per the index, `ErrInvalid`, `ErrNotFound`, `ErrConflict`, `reply`, `decode`, `validKey`, `Config{DBPath, Addr string}`, `configFromEnv() Config`.

- [ ] **Step 1: Write the failing tests**

```go
// errors_test.go
func TestReplyStatus(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{nil, 200},
		{fmt.Errorf("%w: bad key", ErrInvalid), 400},
		{fmt.Errorf("%w: flag x", ErrNotFound), 404},
		{fmt.Errorf("%w: last env", ErrConflict), 409},
		{errors.New("disk on fire"), 500},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		reply(w, map[string]bool{"ok": true}, c.err)
		if w.Code != c.want { t.Errorf("%v: got %d, want %d", c.err, w.Code, c.want) }
	}
}

func TestValidKey(t *testing.T) {
	good := []string{"a", "new-checkout", "v1.2_x", strings.Repeat("a", 64)}
	bad := []string{"", "Upper", "has space", "a/b", strings.Repeat("a", 65), "ü"}
	for _, k := range good { if !validKey(k) { t.Errorf("%q should be valid", k) } }
	for _, k := range bad { if validKey(k) { t.Errorf("%q should be invalid", k) } }
}

func TestDecode(t *testing.T) {
	type body struct{ Name string `json:"name"` }
	try := func(s string) (body, error) {
		var b body
		r := httptest.NewRequest("PUT", "/", strings.NewReader(s))
		return b, decode(httptest.NewRecorder(), r, &b)
	}
	if b, err := try(`{"name":"x"}`); err != nil || b.Name != "x" { t.Fatalf("got %+v, %v", b, err) }
	if b, err := try(``); err != nil || b.Name != "" { t.Fatalf("empty body: %+v, %v", b, err) }
	if _, err := try(`{nope`); !errors.Is(err, ErrInvalid) { t.Fatalf("malformed: %v", err) }
	big := `{"name":"` + strings.Repeat("a", 1<<20) + `"}`
	if _, err := try(big); !errors.Is(err, ErrInvalid) { t.Fatalf("oversize: %v", err) }
	if _, err := try(`{"name":5}`); !errors.Is(err, ErrInvalid) { t.Fatalf("type error: %v", err) }
	if _, err := try(`{"name":"a"} {"name":"b"}`); err != nil { t.Fatalf("first value only: %v", err) }
}
```

```go
// config_test.go
func TestConfigFromEnv(t *testing.T) {
	t.Setenv("BULLSHIP_DB", ""); t.Setenv("BULLSHIP_ADDR", "")
	if c := configFromEnv(); c.DBPath != "bullship.db" || c.Addr != ":8080" { t.Fatalf("defaults: %+v", c) }
	t.Setenv("BULLSHIP_DB", "/tmp/x.db"); t.Setenv("BULLSHIP_ADDR", ":9")
	if c := configFromEnv(); c.DBPath != "/tmp/x.db" || c.Addr != ":9" { t.Fatalf("env: %+v", c) }
}
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test -run 'TestReplyStatus|TestValidKey|TestDecode|TestConfigFromEnv' ./...`
Expected: FAIL (build error: `ErrInvalid`, `validKey`, `decode`, `configFromEnv` undefined).

- [ ] **Step 3: Implement `errors.go` and `config.go`**

Signatures per the index. `reply` uses `errors.Is` to pick the status and writes `err.Error()` via `http.Error`; on success sets `Content-Type: application/json` and JSON-encodes `v`. `decode` wraps the body in `http.MaxBytesReader(w, r.Body, 1<<20)`; `io.EOF` returns nil; **every** other error (syntax, type mismatch such as a number where a string is expected, the 1 MiB cap) is wrapped as `fmt.Errorf("%w: %v", ErrInvalid, err)` so handlers pass it straight to `reply` and get 400. `validKey` uses a package-level `regexp.MustCompile("^[a-z0-9._-]{1,64}$")`. Delete `reply` from `main.go`.

- [ ] **Step 4: Run to verify they pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS (old `main.go` still compiles; its handlers now get 500 via the new `reply`).

- [ ] **Step 5: Commit**

```bash
git add errors.go errors_test.go config.go config_test.go main.go
git commit -m "refactor: add errors.go and config.go"
```

---

### Task 2: Schema, seed, one-shot migration (`db.go`)

**Files:**
- Create: `db.go`
- Test: `db_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces: `func openDB(path string) (*sql.DB, error)`: opens `path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"` with driver `sqlite`, `SetMaxOpenConns(1)`, creates tables (`flags` with its existing columns, `environments(key PK, name) WITHOUT ROWID`, `flag_env(flag_key, env_key, enabled, def, rules, PRIMARY KEY(flag_key, env_key)) WITHOUT ROWID`, all `IF NOT EXISTS`; `flag_env.enabled INTEGER NOT NULL DEFAULT 0`, `def TEXT NOT NULL DEFAULT 'false'`, `rules TEXT NOT NULL DEFAULT '[]'`), then runs the seed (spec §4) in one transaction. Package-level const `ddl` holds the DDL.

The old-DB handling relies on `CREATE TABLE IF NOT EXISTS flags` being a no-op over the old table; do not drop or alter it.

- [ ] **Step 1: Write the failing tests** (`db_test.go`)

```go
func tmpDB(t *testing.T) string { return filepath.Join(t.TempDir(), "t.db") }

func envKeys(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT key FROM environments ORDER BY key`)
	if err != nil { t.Fatal(err) }
	defer rows.Close()
	var out []string
	for rows.Next() { var k string; rows.Scan(&k); out = append(out, k) }
	return out
}

func TestOpenDBFreshSeedsProduction(t *testing.T) {
	db, err := openDB(tmpDB(t))
	if err != nil { t.Fatal(err) }
	defer db.Close()
	if got := envKeys(t, db); !reflect.DeepEqual(got, []string{"production"}) { t.Fatalf("envs = %v", got) }
	var n int
	db.QueryRow(`SELECT count(*) FROM flag_env`).Scan(&n)
	if n != 0 { t.Fatalf("flag_env rows = %d", n) }
}

func TestOpenDBMigratesOldSchemaIntoProduction(t *testing.T) {
	path := tmpDB(t)
	old, err := sql.Open("sqlite", path)
	if err != nil { t.Fatal(err) }
	_, err = old.Exec(`CREATE TABLE flags (key TEXT PRIMARY KEY, description TEXT NOT NULL DEFAULT '',
		enabled INTEGER NOT NULL DEFAULT 0, def TEXT NOT NULL DEFAULT 'false', rules TEXT NOT NULL DEFAULT '[]') WITHOUT ROWID;
		INSERT INTO flags VALUES ('a','first',1,'"x"','[{"conditions":[],"value":1}]'), ('b','',0,'false','[]')`)
	if err != nil { t.Fatal(err) }
	old.Close()

	db, err := openDB(path)
	if err != nil { t.Fatal(err) }
	defer db.Close()
	var en bool; var def, rules string
	err = db.QueryRow(`SELECT enabled, def, rules FROM flag_env WHERE flag_key='a' AND env_key='production'`).Scan(&en, &def, &rules)
	if err != nil || !en || def != `"x"` || rules != `[{"conditions":[],"value":1}]` { t.Fatalf("a: %v %v %q %q", err, en, def, rules) }
	var n int
	db.QueryRow(`SELECT count(*) FROM flag_env WHERE env_key='production'`).Scan(&n)
	if n != 2 { t.Fatalf("production rows = %d, want 2", n) }
}

func TestOpenDBDoesNotReseed(t *testing.T) {
	path := tmpDB(t)
	db, _ := openDB(path)
	db.Exec(`INSERT INTO environments(key,name) VALUES('staging','Staging')`)
	db.Exec(`DELETE FROM environments WHERE key='production'`)
	db.Close()
	db, err := openDB(path)
	if err != nil { t.Fatal(err) }
	defer db.Close()
	if got := envKeys(t, db); !reflect.DeepEqual(got, []string{"staging"}) { t.Fatalf("envs = %v", got) }
}
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test -run TestOpenDB ./...`
Expected: FAIL (`openDB` undefined). If `main.go` still declares `schema`, that does not conflict (`ddl` is the new name).

- [ ] **Step 3: Implement `openDB` in `db.go`**

Seed SQL inside `db.BeginTx`: `SELECT count(*) FROM environments`; when 0, `INSERT INTO environments(key,name) VALUES('production','production')` and `INSERT INTO flag_env(flag_key,env_key,enabled,def,rules) SELECT key,'production',enabled,def,rules FROM flags`. Close the DB on any error before returning it.

- [ ] **Step 4: Run to verify they pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add db.go db_test.go
git commit -m "feat: environments schema and one-shot production seed"
```

---

### Task 3: Store, App and `main.go` cutover

The old `Store`/`schema`/handlers in `main.go` cannot coexist with the new `Store`, so this task replaces them. After it the binary serves the UI only; Tasks 4 and 5 add the routes.

**Files:**
- Create: `store.go`, `app.go`, `helpers_test.go`
- Modify: `main.go` (becomes `main()` only)
- Test: `store_test.go`, `app_test.go`

**Interfaces:**
- Consumes: `openDB` (Task 2); `ErrInvalid/ErrNotFound/ErrConflict`, `validKey` (Task 1); `Flag`, `Rule` from `eval.go`.
- Produces: everything the index lists under `store.go` and `app.go`:
  - `FlagDef{Key, Description string}`, `Env{Key, Name string}`, `State`, `FlagView` (JSON tags per index), `Store`.
  - `newStore(db) (*Store, error)`; `Get(env, key) (Flag, bool)` (false when env or flag unknown; merged definition + state, zero state when none); `List() []FlagView` (sorted by key; `Environments` has an entry for **every** env, zero `State{Default: false, Rules: []}` where unstored); `EvaluateAll(env, ctx) (map[string]json.RawMessage, bool)` (false when env unknown); `Envs() []Env` (sorted by key).
  - `PutFlag`, `DeleteFlag`, `PutEnv`, `DeleteEnv`, `PutState` with `ctx` first. Errors: invalid key → `ErrInvalid`; unknown flag/env → `ErrNotFound` (`DeleteFlag`, `DeleteEnv`, `PutState`); `DeleteEnv` of the last env → `ErrConflict`; `PutEnv` with empty `Name` stores the key as name. `PutState` normalises nil/empty `Default` to `false` and nil `Rules` to `[]`.
  - `PutFlag` updates only `description` (never touches `flag_env`); `PutEnv` updates only `name`. Deletes remove `flag_env` rows in the same transaction.
  - `App`, `newApp(cfg) (*App, error)` (`openDB` + `newStore`; closes DB on failure), `Handler()` (mux with only the embedded UI at `/` so far; the `//go:embed all:web/dist` var `webFS` moves here), `Close() error` (closes DB).
  - `helpers_test.go`: `newTestApp(t, opts ...func(*Config)) (*App, *httptest.Server)`: temp-dir DB, `Addr` unused, `httptest.NewServer(app.Handler())`, `t.Cleanup` closes server then app.
- `main.go`: `cfg := configFromEnv(); app, err := newApp(cfg); log.Fatal on err; log.Println("listening on", cfg.Addr); log.Fatal(http.ListenAndServe(cfg.Addr, app.Handler()))`.

- [ ] **Step 1: Write the failing tests** (`store_test.go`)

```go
func testStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.db")
	db, err := openDB(path)
	if err != nil { t.Fatal(err) }
	st, err := newStore(db)
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { db.Close() })
	return st, path
}

var bg = context.Background()

func mustNil(t *testing.T, err error) { t.Helper(); if err != nil { t.Fatal(err) } }

func TestSameFlagDiffersByEnv(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutEnv(bg, Env{Key: "staging"}))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f"}))
	mustNil(t, st.PutState(bg, "staging", "f", State{Enabled: true, Default: json.RawMessage(`true`)}))
	for env, want := range map[string]string{"staging": "true", "production": "false"} {
		f, ok := st.Get(env, "f")
		if !ok { t.Fatalf("%s: not found", env) }
		v, _ := f.Evaluate(nil)
		if string(v) != want { t.Errorf("%s = %s, want %s", env, v, want) }
	}
	f, _ := st.Get("production", "f")
	if _, why := f.Evaluate(nil); why != "disabled" { t.Errorf("reason = %q", why) }
	if envs := st.Envs(); len(envs) != 2 || envs[1].Name != "staging" { t.Errorf("envs = %+v", envs) }
}

func TestStateSurvivesReopen(t *testing.T) {
	st, path := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f", Description: "d"}))
	rules := []Rule{{Conditions: []Condition{{Attr: "country", Op: "in", Value: []any{"PL"}}}, Value: json.RawMessage(`"x"`)}}
	mustNil(t, st.PutState(bg, "production", "f", State{Enabled: true, Default: json.RawMessage(`"d"`), Rules: rules}))
	st.db.Close()
	db, err := openDB(path); mustNil(t, err)
	defer db.Close()
	st2, err := newStore(db); mustNil(t, err)
	f, ok := st2.Get("production", "f")
	if !ok || !f.Enabled || f.Description != "d" || string(f.Default) != `"d"` { t.Fatalf("%+v ok=%v", f, ok) }
	if v, why := f.Evaluate(map[string]any{"country": "PL"}); string(v) != `"x"` || why != "rule:0" { t.Fatalf("%s %s", v, why) }
}

func TestPutStateDefaults(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f"}))
	mustNil(t, st.PutState(bg, "production", "f", State{Enabled: true}))
	v := st.List()[0].Environments["production"]
	if string(v.Default) != "false" || v.Rules == nil || len(v.Rules) != 0 { t.Fatalf("%+v", v) }
}

func TestDeleteEnvRemovesState(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutEnv(bg, Env{Key: "staging"}))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f"}))
	mustNil(t, st.PutState(bg, "staging", "f", State{Enabled: true}))
	mustNil(t, st.DeleteEnv(bg, "staging"))
	var n int
	st.db.QueryRow(`SELECT count(*) FROM flag_env WHERE env_key='staging'`).Scan(&n)
	if n != 0 { t.Fatalf("rows left = %d", n) }
	if _, ok := st.Get("staging", "f"); ok { t.Fatal("env still resolvable") }
	mustNil(t, st.PutEnv(bg, Env{Key: "staging"})) // recreate: no resurrected state
	if f, _ := st.Get("staging", "f"); f.Enabled { t.Fatal("state resurrected") }
}

func TestDeleteLastEnvRejected(t *testing.T) {
	st, _ := testStore(t)
	if err := st.DeleteEnv(bg, "production"); !errors.Is(err, ErrConflict) { t.Fatalf("err = %v", err) }
	if len(st.Envs()) != 1 { t.Fatal("env was deleted") }
}

func TestDeleteFlagThenRecreateHasNoState(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f"}))
	mustNil(t, st.PutState(bg, "production", "f", State{Enabled: true}))
	mustNil(t, st.DeleteFlag(bg, "f"))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f"}))
	if f, _ := st.Get("production", "f"); f.Enabled { t.Fatal("state resurrected") }
	var n int
	st.db.QueryRow(`SELECT count(*) FROM flag_env`).Scan(&n)
	if n != 0 { t.Fatalf("rows = %d", n) }
}

func TestRedefiningFlagOrRenamingEnvKeepsState(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f", Description: "one"}))
	mustNil(t, st.PutState(bg, "production", "f", State{Enabled: true}))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f", Description: "two"}))
	mustNil(t, st.PutEnv(bg, Env{Key: "production", Name: "Prod"}))
	f, _ := st.Get("production", "f")
	if !f.Enabled || f.Description != "two" || st.Envs()[0].Name != "Prod" { t.Fatalf("%+v %+v", f, st.Envs()) }
}

func TestStoreErrors(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f"}))
	checks := map[string]struct{ got, want error }{
		"bad flag key":      {st.PutFlag(bg, FlagDef{Key: "Bad Key"}), ErrInvalid},
		"bad env key":       {st.PutEnv(bg, Env{Key: ""}), ErrInvalid},
		"state unknown env": {st.PutState(bg, "nope", "f", State{}), ErrNotFound},
		"state unknown flag": {st.PutState(bg, "production", "nope", State{}), ErrNotFound},
		"delete unknown flag": {st.DeleteFlag(bg, "nope"), ErrNotFound},
		"delete unknown env":  {st.DeleteEnv(bg, "nope"), ErrNotFound},
	}
	for name, c := range checks {
		if !errors.Is(c.got, c.want) { t.Errorf("%s: got %v, want %v", name, c.got, c.want) }
	}
	var n int
	st.db.QueryRow(`SELECT count(*) FROM flag_env`).Scan(&n)
	if n != 0 { t.Fatalf("failed PutState left %d rows", n) }
}

func TestEvaluateAllAndGetUnknown(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "a"}))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "b"}))
	mustNil(t, st.PutState(bg, "production", "b", State{Enabled: true, Default: json.RawMessage(`7`)}))
	out, ok := st.EvaluateAll("production", nil)
	if !ok || string(out["a"]) != "false" || string(out["b"]) != "7" { t.Fatalf("%v %v", out, ok) }
	if _, ok := st.EvaluateAll("nope", nil); ok { t.Fatal("unknown env evaluated") }
	if _, ok := st.Get("production", "nope"); ok { t.Fatal("unknown flag found") }
}
```

`app_test.go`:

```go
func TestNewAppReopensSameDB(t *testing.T) {
	cfg := Config{DBPath: filepath.Join(t.TempDir(), "a.db")}
	for i := 0; i < 2; i++ {
		a, err := newApp(cfg)
		if err != nil { t.Fatal(err) }
		if got := a.store.Envs(); len(got) != 1 || got[0].Key != "production" { t.Fatalf("round %d: %+v", i, got) }
		if err := a.Close(); err != nil { t.Fatal(err) }
	}
}
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./... 2>&1 | head -20`
Expected: FAIL (redeclared `Store`/`newStore` between `main.go` and tests, or undefined `FlagDef`/`State`).

- [ ] **Step 3: Implement `store.go`, `app.go`, `helpers_test.go`; shrink `main.go`**

Signatures as in Interfaces. Loading in `newStore`: three queries (`flags(key,description)`, `environments`, `flag_env`); unmarshal `rules` text into `[]Rule`. Writes: validate keys, take `s.mu.Lock()`, run SQL in one `db.BeginTx(ctx, nil)` transaction (upserts use `ON CONFLICT ... DO UPDATE`; `DeleteEnv` counts envs and the target's existence under the lock before deleting), commit, then update the maps. Put the `ponytail:` whole-dataset-in-RAM comment on `Store`. Delete `schema`, old `Store`, and all old handlers from `main.go`.

- [ ] **Step 4: Run to verify they pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS (`eval_test.go` unchanged and green).

- [ ] **Step 5: Commit**

```bash
git add store.go store_test.go app.go app_test.go helpers_test.go main.go
git commit -m "feat: per-environment store, App, main.go restructure"
```

---

### Task 4: Flag and environment definition routes

**Files:**
- Create: `api_flags.go`, `api_envs.go`
- Modify: `app.go` (`Handler` registers the route groups), `helpers_test.go` (add `do`, `put`)
- Test: `api_test.go`

**Interfaces:**
- Consumes: `Store` methods, `reply`, `decode`, `validKey`, `newTestApp` (Task 3).
- Produces: `func (a *App) flagRoutes(mux *http.ServeMux)` in `api_flags.go`, `func (a *App) envRoutes(mux *http.ServeMux)` in `api_envs.go`; helpers `do(t, srv, method, path, body) (int, string)` and `put(t, srv, path, body)` (fails the test on non-2xx; `put` calls `do` with `PUT`).
- Routes: `GET /api/flags`, `PUT /api/flags/{key}` (body `{description}`; response `{key, description}`), `DELETE /api/flags/{key}`, `GET /api/environments`, `PUT /api/environments/{env}` (body `{name}`, empty body allowed; response `{key, name}`), `DELETE /api/environments/{env}`. Deletes respond `{"ok":true}`. `GET /api/flags` and `GET /api/environments` return `[]` (not `null`) when empty. `FlagDef`/`Env` need JSON tags `key`/`description`/`name`; add them in `store.go` if Task 3 left them untagged.

- [ ] **Step 1: Write the failing tests** (`api_test.go`)

```go
func TestFlagAndEnvCRUD(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/flags/new-checkout", `{"description":"New checkout flow"}`)
	code, body := do(t, srv, "GET", "/api/flags", "")
	want := `[{"key":"new-checkout","description":"New checkout flow","environments":{"production":{"enabled":false,"default":false,"rules":[]},"staging":{"enabled":false,"default":false,"rules":[]}}}]`
	if code != 200 || strings.TrimSpace(body) != want { t.Fatalf("%d %s", code, body) }
	code, body = do(t, srv, "GET", "/api/environments", "")
	if code != 200 || strings.TrimSpace(body) != `[{"key":"production","name":"production"},{"key":"staging","name":"Staging"}]` { t.Fatalf("%d %s", code, body) }
	if code, _ := do(t, srv, "DELETE", "/api/flags/new-checkout", ""); code != 200 { t.Fatal(code) }
	if _, body := do(t, srv, "GET", "/api/flags", ""); strings.TrimSpace(body) != `[]` { t.Fatalf("flags = %s", body) }
}

func TestEnvNameDefaultsToKeyOnEmptyBody(t *testing.T) {
	_, srv := newTestApp(t)
	code, body := do(t, srv, "PUT", "/api/environments/qa", "")
	if code != 200 || strings.TrimSpace(body) != `{"key":"qa","name":"qa"}` { t.Fatalf("%d %s", code, body) }
}

func TestDeleteLastEnvIs409(t *testing.T) {
	_, srv := newTestApp(t)
	if code, _ := do(t, srv, "DELETE", "/api/environments/production", ""); code != 409 { t.Fatal(code) }
}

func TestRouteErrors(t *testing.T) {
	_, srv := newTestApp(t)
	cases := []struct{ method, path, body string; want int }{
		{"PUT", "/api/flags/Bad_Key", `{}`, 400},
		{"PUT", "/api/environments/has space", `{}`, 400},
		{"PUT", "/api/flags/x", `{nope`, 400},
		{"PUT", "/api/flags/x", `{"description":"` + strings.Repeat("a", 1<<20) + `"}`, 400},
		{"DELETE", "/api/flags/missing", "", 404},
		{"DELETE", "/api/environments/missing", "", 404},
		{"GET", "/api/flags/x", "", 404}, // removed route
		{"POST", "/api/evaluate", "", 404}, // removed route; falls through to the static file server
	}
	for _, c := range cases {
		code, _ := do(t, srv, c.method, c.path, c.body)
		if code != c.want { t.Errorf("%s %s: %d, want %d", c.method, c.path, code, c.want) }
	}
}

func TestRedefineFlagKeepsOtherEnvState(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"one"}`)
	mustNil(t, a.store.PutState(bg, "production", "f", State{Enabled: true}))
	put(t, srv, "/api/flags/f", `{"description":"two"}`)
	put(t, srv, "/api/environments/production", `{"name":"Prod"}`)
	if f, _ := a.store.Get("production", "f"); !f.Enabled || f.Description != "two" { t.Fatalf("%+v", f) }
}
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test -run 'TestFlagAndEnvCRUD|TestEnvName|TestDeleteLast|TestRouteErrors|TestRedefine' ./...`
Expected: FAIL (`do` undefined; once defined, 404 on every `/api` route).

- [ ] **Step 3: Implement the helpers, route groups, and register them in `App.Handler`**

Each handler is `decode` → store call → `reply`. `PUT /api/flags/{key}` builds `FlagDef{Key: r.PathValue("key"), Description: body.Description}`; `PUT /api/environments/{env}` builds `Env{Key, Name}` and replies with the stored name (key when empty). `Envs()`/`List()` results must be non-nil slices. `do` builds a request with `strings.NewReader(body)`, returns status and body text.

- [ ] **Step 4: Run to verify they pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add api_flags.go api_envs.go app.go helpers_test.go api_test.go store.go
git commit -m "feat: flag and environment definition routes"
```

---

### Task 5: State and evaluate routes

**Files:**
- Modify: `api_envs.go` (state + evaluate handlers; registered inside `envRoutes`)
- Test: `api_state_test.go`

**Interfaces:**
- Consumes: `Store.PutState/Get/EvaluateAll`, `decode`, `reply`, `validKey`, `do`/`put`.
- Produces routes: `PUT /api/environments/{env}/flags/{key}` (body `State`, response the stored `State`), `POST /api/environments/{env}/evaluate/{key}` (response `{key, value, reason}`), `POST /api/environments/{env}/evaluate` (response `{key: value, ...}`, `{}` when no flags). Evaluate context is a JSON object, empty body = empty context; a non-object body (`[1]`, `"s"`, `5`) gives 400 (decode into `map[string]any`). Invalid key → 400 via `validKey` (private helper `checkKeys(keys ...string) error` returning `ErrInvalid`).

- [ ] **Step 1: Write the failing tests** (`api_state_test.go`)

```go
const ruleState = `{"enabled":true,"default":false,"rules":[{"conditions":[{"attr":"country","op":"in","value":["PL","DE"]}],"value":true}]}`

func TestSpecExample(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/flags/new-checkout", `{"description":"New checkout flow"}`)
	put(t, srv, "/api/environments/staging/flags/new-checkout", ruleState)
	code, body := do(t, srv, "POST", "/api/environments/staging/evaluate/new-checkout", `{"country":"PL"}`)
	if code != 200 || strings.TrimSpace(body) != `{"key":"new-checkout","value":true,"reason":"rule:0"}` { t.Fatalf("%d %s", code, body) }
	code, body = do(t, srv, "POST", "/api/environments/production/evaluate/new-checkout", `{"country":"PL"}`)
	if code != 200 || strings.TrimSpace(body) != `{"key":"new-checkout","value":false,"reason":"disabled"}` { t.Fatalf("%d %s", code, body) }
}

func TestPutStateResponseAndDefaults(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{}`)
	code, body := do(t, srv, "PUT", "/api/environments/production/flags/f", `{"enabled":true}`)
	if code != 200 || strings.TrimSpace(body) != `{"enabled":true,"default":false,"rules":[]}` { t.Fatalf("%d %s", code, body) }
	_, list := do(t, srv, "GET", "/api/flags", "")
	if !strings.Contains(list, `"production":{"enabled":true,"default":false,"rules":[]}`) { t.Fatal(list) }
}

func TestEvaluateEmptyBodyAndAll(t *testing.T) {
	_, srv := newTestApp(t)
	if code, body := do(t, srv, "POST", "/api/environments/production/evaluate", ""); code != 200 || strings.TrimSpace(body) != `{}` { t.Fatalf("%d %s", code, body) }
	put(t, srv, "/api/flags/a", `{}`)
	put(t, srv, "/api/flags/b", `{}`)
	put(t, srv, "/api/environments/production/flags/b", `{"enabled":true,"default":7}`)
	code, body := do(t, srv, "POST", "/api/environments/production/evaluate", "")
	if code != 200 || strings.TrimSpace(body) != `{"a":false,"b":7}` { t.Fatalf("%d %s", code, body) }
	code, body = do(t, srv, "POST", "/api/environments/production/evaluate/a", "")
	if code != 200 || strings.TrimSpace(body) != `{"key":"a","value":false,"reason":"disabled"}` { t.Fatalf("%d %s", code, body) }
}

func TestStateAndEvaluateErrors(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{}`)
	cases := []struct{ method, path, body string; want int }{
		{"PUT", "/api/environments/nope/flags/f", `{}`, 404},
		{"PUT", "/api/environments/production/flags/nope", `{}`, 404},
		{"PUT", "/api/environments/production/flags/f", `{bad`, 400},
		{"PUT", "/api/environments/production/flags/F", `{}`, 400},
		{"POST", "/api/environments/nope/evaluate", "", 404},
		{"POST", "/api/environments/nope/evaluate/f", "", 404},
		{"POST", "/api/environments/production/evaluate/missing", "", 404},
		{"POST", "/api/environments/production/evaluate/f", `[1]`, 400},
		{"POST", "/api/environments/production/evaluate", `{oops`, 400},
		{"POST", "/api/environments/production/evaluate/f", `{"x":"` + strings.Repeat("a", 1<<20) + `"}`, 400},
	}
	for _, c := range cases {
		if code, _ := do(t, srv, c.method, c.path, c.body); code != c.want { t.Errorf("%s %s: %d, want %d", c.method, c.path, code, c.want) }
	}
}
```

- [ ] **Step 2: Run to verify they fail**

Run: `go test -run 'TestSpecExample|TestPutState|TestEvaluate|TestStateAndEvaluate' ./...`
Expected: FAIL (404 on the new routes).

- [ ] **Step 3: Implement the handlers in `api_envs.go`**

State handler: `decode` into `State`, `PutState`, then reply with the normalised state from `Get`-side data (read it back from the store, e.g. via a private `(s *Store) state(env, key string) State`). Evaluate-one: `Get(env, key)`; unknown env and unknown flag both `ErrNotFound` (wrap with detail text). Evaluate-all: `EvaluateAll`; ensure a non-nil map so an empty result encodes as `{}`.

- [ ] **Step 4: Run to verify they pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add api_envs.go api_state_test.go store.go
git commit -m "feat: per-environment state and evaluate routes"
```

---

### Task 6: UI: `api.ts`, Flags and Environments pages

**Files:**
- Create: `web/src/api.ts`, `web/src/pages/Flags.svelte`, `web/src/pages/Environments.svelte`
- Modify: `web/src/App.svelte`, `web/src/mock.ts` (remove the `Flags` and `Environments` entries from `tables`; other pages stay mock)

**Interfaces:**
- Consumes: M1 routes (Tasks 4 and 5).
- Produces (`api.ts`):
  - `type Rule = { conditions: { attr: string; op: string; value: unknown }[]; value: unknown }`
  - `type State = { enabled: boolean; default: unknown; rules: Rule[] }`
  - `type FlagView = { key: string; description: string; environments: Record<string, State> }`
  - `type Env = { key: string; name: string }`
  - `listFlags(): Promise<FlagView[]>`, `putFlag(key: string, description: string): Promise<void>`, `deleteFlag(key: string): Promise<void>`
  - `listEnvs(): Promise<Env[]>`, `putEnv(key: string, name: string): Promise<void>`, `deleteEnv(key: string): Promise<void>`
  - `putState(env: string, flag: string, st: State): Promise<State>`
  - Every function rejects with `new Error(await res.text())` on a non-2xx response (private `call` helper); `fetch` uses relative URLs.
- `App.svelte`: keeps menu; renders `<Flags />` when `active === 'Flags'`, `<Environments />` when `'Environments'`, otherwise the existing mock table/playground branches.

UI has no unit-test runner in this repo; the gate is `npm run check && npm run build` plus the smoke step.

- [ ] **Step 1: Write `web/src/api.ts`** with the exact exports above.

- [ ] **Step 2: Write `pages/Environments.svelte`**

Loads `listEnvs()` on mount; table columns `Key`, `Name`, and an action column. Create form: inputs `key` (pattern `[a-z0-9._-]{1,64}`, required) and `name`; submit calls `putEnv` then reloads. Delete button per row calls `deleteEnv`; it is `disabled` with `title="Last environment cannot be deleted"` when only one row exists. Errors from the API render in a `<p role="alert">` above the table. Reuse existing classes (`.scroll`, `table`, `.badge`); form styles go in `app.css` only if needed.

- [ ] **Step 3: Write `pages/Flags.svelte`**

Loads `listFlags()` and `listEnvs()` on mount (env columns come from `listEnvs()` order). Table: `Name` (key, description as `title`), one column per environment header with the env **name**, then a delete action column. Each env cell is a `<button role="switch" aria-checked={st.enabled}>` styled with `.badge on|off` showing `ON`/`OFF`. A single `setEnabled(flag, env, enabled)` function sends `putState(env, flag.key, { ...current, enabled })`, spreading the existing state so `default` and `rules` are preserved, then updates the row from the returned `State`. Create form (key, description) calls `putFlag` and reloads; empty list shows "No flags yet". Errors render in `<p role="alert">`.

- [ ] **Step 4: Wire `App.svelte` and prune `mock.ts`**

- [ ] **Step 5: Run UI gates**

Run: `cd web && npm run check && npm run build`
Expected: both exit 0.

- [ ] **Step 6: Manual browser smoke**

Run: `go vet ./... && go test -race ./... && BULLSHIP_DB=/tmp/m1-smoke.db go run .` then open http://localhost:8080.
Expected and to do, in order:
1. Environments shows one row `production`; its Delete button is disabled.
2. Create `staging` / `Staging`: two rows; both Delete buttons enabled. Create `Bad Key`: browser pattern validation blocks it.
3. Flags shows columns `production` and `Staging`. Create `new-checkout` / `New checkout flow`: row appears, both switches `OFF`.
4. Click the `Staging` switch: it shows `ON`; reload the page, it still shows `ON`, `production` still `OFF`.
5. In another shell: `curl -X PUT localhost:8080/api/environments/staging/flags/new-checkout -d '{"enabled":true,"default":false,"rules":[{"conditions":[{"attr":"country","op":"eq","value":"PL"}],"value":true}]}'`, then toggle the switch off and on in the UI and check `curl -s localhost:8080/api/flags`: the staging `rules` array is still present.
6. Delete `staging` in Environments: Flags no longer has the column; Delete on `production` is disabled again.
7. Segments, Playground, API keys and Settings still show their mock data.

- [ ] **Step 7: Commit**

```bash
git add web/src
git commit -m "feat(ui): live Flags and Environments pages"
```

---

### Task 7: Docs and spec status

**Files:**
- Modify: `docs/arc42.md`, `docs/milestone-1-flags-environments.md`

**Interfaces:** Consumes/Produces nothing.

- [ ] **Step 1: Flip the spec status**

In `docs/milestone-1-flags-environments.md` replace the status blockquote with `> **Status: IMPLEMENTED.** ...` (keep the link to arc42); change §2 "Current state" heading to "Baseline (before M1)"; change "(planned)" in §5 and §7 headings to nothing.

- [ ] **Step 2: Update `docs/arc42.md`**

- §3.2: routes now under the M1 table; evaluation is environment-scoped.
- §5.2: replace the `main.go` HTTP-layer and Store rows with rows per file (`main.go`, `config.go`, `app.go`, `db.go`, `errors.go`, `store.go`, `api_flags.go`, `api_envs.go`); Web UI row: Flags and Environments pages are live (`api.ts`, `pages/`), the rest on mock data.
- §5.3/§5.4: describe definition + per-environment state, `Store.Get(env, key)` merging into `Flag`; delete "Planned structure (milestone 1)" content that is now fact.
- §6: Evaluate = `POST /api/environments/{env}/evaluate[/{key}]`; Change = write order SQLite then memory; Startup = `openDB` creates tables and seeds `production` once when `environments` is empty.
- §8: Persistence row (new tables, seed; still no migration framework; **add one before the next schema change**), Error handling row (sentinel errors → 400/404/409/500 via `reply`), Testing row (`helpers_test.go`: `newTestApp`, `do`, `put`; store and API tests).
- §9: ADR #5 and #6 status Accepted; add row "Sentinel errors map to HTTP status in one place (`reply`)", Accepted.
- §12 glossary (if present): add Environment, Flag definition, Flag state.

- [ ] **Step 3: Run gates**

Run: `go vet ./... && go test -race ./... && (cd web && npm run check && npm run build)`
Expected: all pass.

- [ ] **Step 4: Commit**

```bash
git add docs/arc42.md docs/milestone-1-flags-environments.md
git commit -m "docs: M1 implemented; update arc42"
```
