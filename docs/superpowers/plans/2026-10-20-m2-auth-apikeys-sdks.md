# M2 Auth, API Keys, SDKs Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Writes stop being open: every `/api/` route needs an API key, server and client keys are bound to one environment (and optionally to projects), and applications get official Go and TypeScript SDKs.

**Architecture:** `eval.go` moves into package `eval`, gaining `eval.Config` (one environment's flags). The Store keeps one immutable `*eval.Config` per env, rebuilt on every write, so server evaluation, the config routes and the Go SDK all run the same code. `auth.go`/`apikeys.go` hold an in-memory hash→key map (no disk read on the evaluate path) and a `Require` middleware wrapped around each route. The Go SDK pulls the config over SSE (polling fallback) and evaluates locally; the TS SDK subscribes to the evaluated-map stream.

**Tech Stack:** Go stdlib (`crypto/sha256`, `crypto/rand`, `encoding/base32`, `net/http`), `modernc.org/sqlite` (existing), plain `testing` + `httptest`; TypeScript + vitest for `sdk/js`; Svelte 5 for the UI.

**Spec:** [docs/superpowers/specs/2026-10-20-core-milestones-m2-m5-design.md](../specs/2026-10-20-core-milestones-m2-m5-design.md) §M2. Names: [milestones index](2026-10-20-milestones-index.md) "M2: produces".

**Precondition:** M1, B1 and B2 have merged: `newApp`/`App.Handler`, `Store` with `Get/List/EvaluateAll/Envs/Projects`, `Broker` + `streamHandler`, `migrations`/`migrate`, `newTestApp`/`do`/`put`, `web/src/api.ts` and the page components.

## Global Constraints

- Token format `bs_<type>_<26 chars base32>`: type is `admin|server|client`; 16 random bytes, lowercase base32 without padding. Only the SHA-256 (hex) is stored; the full token is returned once, in the create response.
- Header `Authorization: Bearer <token>`; `?key=<token>` is accepted only on routes ending `/stream` (B1 stream and config stream).
- Missing/unknown/revoked token → 401. Valid key of the wrong type, or a server/client key on another env's path → 403.
- `admin` calls everything; `server` calls evaluate, stream, config, config stream; `client` calls evaluate and stream. Server/client keys are env-bound.
- Keys carry `projects` (default `["*"]`); evaluate, config and stream return only flags in those projects.
- `last_used_at` is updated in memory and flushed to SQLite every 60 s.
- `BULLSHIP_ADMIN_TOKEN` is an admin credential that is never stored. If it is unset and no *active* admin key exists, startup creates one and logs the token once.
- `BULLSHIP_CORS_ORIGINS` is a comma list; matching origins get CORS headers on evaluate and stream routes only; `OPTIONS` preflight is answered there.
- Evaluate path makes no SQLite read. Schema change = one appended element of `migrations`.
- Errors are plain text via `reply`; status comes from sentinel errors only. No new Go dependencies. Known ceilings get `ponytail:` comments.
- Go SDK API: `New`, `Bool`, `Value`, `Ready`, `Close`; before the first config it answers with reason `not_ready`. TS SDK: ES module for browser and Node 20+.

## Review Focus

1. A revoked key must fail on its very next request, not after a flush or restart: `TestRevokedKeyRejectedImmediately` (Task 2).
2. `?key=` must not authenticate management routes (tokens would leak into access logs): `TestQueryKeyOnlyOnStreamRoutes` (Task 2).
3. A project-scoped key must see nothing outside its projects on evaluate-all, evaluate-one (404), stream and config: `TestProjectScopedKeys` (Task 3), `TestConfigScopedToKeyProjects` (Task 4).
4. CORS must not leak: disallowed origin gets no headers, and management routes get none even for an allowed origin: `TestCORS` (Task 3).
5. Go callers pass `int` context values; `gt`/`lt` only match `float64`, so the SDK must normalise the context or it silently disagrees with the server: `TestBoolNormalizesContext` (Task 5).

---

### Task 1: Package `eval`, `eval.Config`, per-env snapshots in the Store

**Files:**
- Move: `eval.go` → `eval/eval.go` (`package eval`), `eval_test.go` → `eval/eval_test.go`
- Create: `eval/config.go`, `eval/config_test.go`
- Modify: `store.go` (types, snapshots, `Config`, `EvaluateAll`), `api_envs.go`, `api_flags.go`, `stream.go` (type references only)
- Test: `store_test.go`

**Interfaces:**
- Consumes: M1 `Store` (`defs`, `envs`, `state` maps under `s.mu`), B1 `s.broker.Publish*` call sites, B2 `FlagDef.Project`.
- Produces (exactly the contract):
  - `eval.Condition`, `eval.Rule`, `eval.Flag` (exported; `Flag.Evaluate(ctx) (json.RawMessage, string)` unchanged; the condition matcher stays unexported)
  - `type Config struct { Version int64 \`json:"version"\`; Flags map[string]Flag \`json:"flags"\` }`
  - `func (c *Config) Evaluate(key string, ctx map[string]any) (value json.RawMessage, reason string, ok bool)`
  - `func (c *Config) EvaluateAll(ctx map[string]any) map[string]json.RawMessage`
  - `func (s *Store) Config(env string, projects []string) (*eval.Config, bool)`; `nil` or any element `"*"` = all projects; `false` for unknown env.

- [ ] **Step 1: Move the package** with `git mv eval.go eval/eval.go && git mv eval_test.go eval/eval_test.go`; change both to `package eval`, export `Condition`, `Rule`, `Flag` (already capitalised), fix `main` references (`eval.Flag`, `eval.Rule`, `State.Rules []eval.Rule`). Behaviour unchanged.

- [ ] **Step 2: Write the failing tests**

`eval/config_test.go`:
```go
func testConfig() *Config {
	return &Config{Version: 3, Flags: map[string]Flag{
		"f": {Key: "f", Enabled: true, Default: json.RawMessage(`false`), Rules: []Rule{{
			Conditions: []Condition{{Attr: "country", Op: "in", Value: []any{"PL"}}},
			Value:      json.RawMessage(`true`)}}},
		"off": {Key: "off", Default: json.RawMessage(`"x"`)},
	}}
}

func TestConfigEvaluate(t *testing.T) {
	c := testConfig()
	v, reason, ok := c.Evaluate("f", map[string]any{"country": "PL"})
	if string(v) != "true" || reason != "rule:0" || !ok { t.Fatalf("%s %s %v", v, reason, ok) }
	if v, reason, _ := c.Evaluate("off", nil); string(v) != `"x"` || reason != "disabled" { t.Fatalf("%s %s", v, reason) }
	if _, _, ok := c.Evaluate("missing", nil); ok { t.Fatal("unknown flag reported ok") }
}

func TestConfigEvaluateAllAndJSONRoundTrip(t *testing.T) {
	b, _ := json.Marshal(testConfig())
	var c Config
	if err := json.Unmarshal(b, &c); err != nil { t.Fatal(err) }
	got := c.EvaluateAll(map[string]any{"country": "PL"})
	if string(got["f"]) != "true" || string(got["off"]) != `"x"` || len(got) != 2 { t.Fatalf("%v", got) }
	if c.Version != 3 { t.Fatalf("version %d", c.Version) }
}
```
`store_test.go` (uses `newTestApp`; `a.store` is the Store; create flags through `put`):
```go
func TestStoreConfigSnapshotImmutable(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	c1, ok := a.store.Config("production", nil)
	if !ok { t.Fatal("production missing") }
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	c2, _ := a.store.Config("production", nil)
	if c1 == c2 || c2.Version <= c1.Version { t.Fatalf("versions %d -> %d", c1.Version, c2.Version) }
	if c1.Flags["f"].Enabled { t.Fatal("old snapshot mutated") }
	if _, ok := a.store.Config("nope", nil); ok { t.Fatal("unknown env ok") }
}

func TestStoreConfigProjectFilter(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/projects/a", `{"name":"A"}`)
	put(t, srv, "/api/projects/b", `{"name":"B"}`)
	put(t, srv, "/api/flags/fa", `{"project":"a"}`)
	put(t, srv, "/api/flags/fb", `{"project":"b"}`)
	for _, tc := range []struct{ projects []string; want int }{
		{nil, 2}, {[]string{"*"}, 2}, {[]string{"a"}, 1}, {[]string{"a", "b"}, 2}, {[]string{"zzz"}, 0},
	} {
		c, _ := a.store.Config("production", tc.projects)
		if len(c.Flags) != tc.want { t.Fatalf("%v: %d flags, want %d", tc.projects, len(c.Flags), tc.want) }
	}
	c1, _ := a.store.Config("production", []string{"a"})
	c2, _ := a.store.Config("production", []string{"a"})
	if c1 != c2 { t.Fatal("scoped view not memoised") }
}
```

- [ ] **Step 3: Run to verify failure**

Run: `go test ./eval/... && go test -run TestStoreConfig ./...`
Expected: FAIL, `undefined: Config` / `a.store.Config undefined`.

- [ ] **Step 4: Implement `eval/config.go`** with `Config`, `Evaluate` (unknown key → `nil, "", false`), `EvaluateAll` per the signatures above.

- [ ] **Step 5: Implement snapshots in `store.go`.** Private `type envSnap struct { cfg *eval.Config; project map[string]string; views sync.Map }` (`project` = flag key → project; `views` = memoised scoped configs keyed by sorted-and-joined project list). `Store` gains `snaps map[string]*envSnap` and `versions map[string]int64`. Private `rebuild(env string)` / `rebuildAll()` (caller holds `s.mu`) build the merged `eval.Config` from `defs`+`state` exactly as `Get` merges (missing state = disabled, default `false`) and bump `versions[env]`. `newStore` calls `rebuildAll`. Call sites, each *before* the matching `broker.Publish*` call: state put → `rebuild(env)`; def put / delete → `rebuildAll()`; env put → `rebuild(env)`; env delete → `delete(s.snaps, env)`. `Config(env, projects)` takes `RLock`; for nil/`"*"` returns `snap.cfg`; otherwise returns the memoised filtered copy (same `Version`). `EvaluateAll` becomes `c, ok := s.Config(env, nil); return c.EvaluateAll(ctx), ok`. `// ponytail: version counter is per process and restarts at 1; SDKs never compare versions.`

- [ ] **Step 6: Run the whole suite**

Run: `go vet ./... && go test -race ./...`
Expected: PASS (M1/B1/B2 tests unchanged in behaviour).

- [ ] **Step 7: Commit**

```bash
git add -A eval eval.go eval_test.go store.go api_envs.go api_flags.go stream.go store_test.go
git commit -m "refactor(eval): move evaluation into package eval with per-env Config snapshots"
```

---

### Task 2: API keys, `Auth`, `Require`, bootstrap admin key, test helpers

**Files:**
- Create: `auth.go`, `apikeys.go`, `auth_test.go`
- Modify: `config.go` (+ `config_test.go`), `app.go`, `errors.go`, `migrate.go` (append one migration), `helpers_test.go`, every `*_test.go` that builds its own `http.Request`/uses `http.Get`

**Interfaces:**
- Consumes: `migrations`, `reply`, `decode`, `validKey`, `Store.Envs()`, `Store.Projects()`.
- Produces (contract names/signatures verbatim): `KeyType`+`KeyAdmin/KeyServer/KeyClient`, `APIKey` (JSON tags `id,name,type,env,projects,prefix,created_at,last_used_at,revoked_at`), `Principal`, `ErrUnauthorized` (401), `ErrForbidden` (403), `withPrincipal`, `principalFrom`, `newAuth`, `(*Auth).Authenticate/Require/CreateKey/RevokeKey/Keys`, `Config.AdminToken`, `Config.CORSOrigins`, `App.auth`, `testAdminToken`, `doAs`. Private additions: `(*Auth).Close() error` (stops the flush loop and flushes), `(*Auth).flushUsed(ctx context.Context) error`.
- Semantics fixed here: `Require(types...)` always lets `KeyAdmin` through; `Require()` = admin only. On pass it stores the `Principal` in the request context. The env-token principal is `Principal{Kind:"apikey", ID:"env-token", Name:"BULLSHIP_ADMIN_TOKEN", KeyType:KeyAdmin, Projects:["*"]}`. Create response body: `{"key": APIKey, "token": "<full token>"}`. `DELETE` is idempotent for an already revoked key, 404 for an unknown id.

- [ ] **Step 1: Write the failing tests** in `auth_test.go`

```go
func TestCreateKeyTokenShape(t *testing.T) {
	a, srv := newTestApp(t)
	code, body := do(t, srv, "POST", "/api/api-keys", `{"name":"be","type":"server","env":"production"}`)
	if code != 200 { t.Fatalf("%d %s", code, body) }
	var out struct{ Key APIKey; Token string }
	json.Unmarshal([]byte(body), &out)
	if !regexp.MustCompile(`^bs_server_[a-z2-7]{26}$`).MatchString(out.Token) { t.Fatal(out.Token) }
	if !strings.HasPrefix(out.Token, out.Key.Prefix) || len(out.Key.Prefix) != len("bs_server_")+4 { t.Fatal(out.Key.Prefix) }
	_, list := do(t, srv, "GET", "/api/api-keys", "")
	if strings.Contains(list, out.Token) { t.Fatal("list leaks token") }
	var h string
	a.db.QueryRow(`SELECT hash FROM api_keys WHERE id=?`, out.Key.ID).Scan(&h)
	sum := sha256.Sum256([]byte(out.Token))
	if h != hex.EncodeToString(sum[:]) { t.Fatalf("stored %q", h) }
}

func TestAuthStatusMatrix(t *testing.T) {
	_, srv := newTestApp(t)
	tok := func(typ, env string) string { /* POST /api/api-keys as admin, return token */ }
	cases := []struct{ name, token, method, path string; want int }{
		{"admin flags", testAdminToken, "GET", "/api/flags", 200},
		{"server flags", tok("server", "production"), "GET", "/api/flags", 403},
		{"client flags", tok("client", "production"), "GET", "/api/flags", 403},
		{"client keys", tok("client", "production"), "GET", "/api/api-keys", 403},
		{"none", "", "GET", "/api/flags", 401},
		{"bogus", "bs_admin_nope", "GET", "/api/flags", 401},
		{"write without token", "", "PUT", "/api/flags/x", 401},
	}
	for _, c := range cases { /* doAs; compare status */ }
}

func TestRevokedKeyRejectedImmediately(t *testing.T) {
	_, srv := newTestApp(t)
	// create admin key, doAs GET /api/flags → 200; DELETE /api/api-keys/{id} → 200;
	// same token → 401; DELETE again → 200 (idempotent); DELETE /api/api-keys/nope → 404
}

func TestQueryKeyOnlyOnStreamRoutes(t *testing.T) {
	a, _ := newTestApp(t)
	for path, ok := range map[string]bool{
		"/api/flags?key=" + testAdminToken: false,
		"/api/environments/production/evaluate?key=" + testAdminToken: false,
		"/api/environments/production/stream?key=" + testAdminToken: true,
		"/api/environments/production/config/stream?key=" + testAdminToken: true,
	} {
		_, err := a.auth.Authenticate(httptest.NewRequest("GET", path, nil))
		if (err == nil) != ok || (!ok && !errors.Is(err, ErrUnauthorized)) { t.Fatalf("%s: %v", path, err) }
	}
}

func TestCreateKeyValidation(t *testing.T) // table, all via do(): bad type, empty name, server w/o env, unknown env, admin with env, bad project key, unknown project → 400; {"name":"ok","type":"server","env":"production","projects":["default"]} → 200

func TestBootstrapAdminKey(t *testing.T) {
	db, _ := openDB(filepath.Join(t.TempDir(), "b.db"))
	var logs bytes.Buffer
	log.SetOutput(&logs); defer log.SetOutput(os.Stderr)
	// 1. newAuth(db, "envtok"): len(Keys())==0; Authenticate with Bearer envtok → Principal{KeyType: KeyAdmin, ID: "env-token"}
	// 2. newAuth(db, ""): exactly one admin key; logs contain one match of `bs_admin_[a-z2-7]{26}` which authenticates
	// 3. newAuth(db, "") again: still one key, nothing new logged
	// 4. RevokeKey on that key, newAuth(db, "") again: a NEW admin key is created and logged (lockout recovery)
}

func TestLastUsedFlushed(t *testing.T) // CreateKey, Authenticate it, flushUsed(ctx); Keys() LastUsedAt != nil; fresh newAuth on same db still shows it

func TestReplyMapsAuthErrors(t *testing.T) // reply(rec, nil, fmt.Errorf("%w: x", ErrUnauthorized)) → 401; ErrForbidden → 403
```
`config_test.go`:
```go
func TestConfigFromEnvAuth(t *testing.T) {
	t.Setenv("BULLSHIP_ADMIN_TOKEN", "tok")
	t.Setenv("BULLSHIP_CORS_ORIGINS", " https://a.example, ,https://b.example ")
	c := configFromEnv()
	if c.AdminToken != "tok" || !slices.Equal(c.CORSOrigins, []string{"https://a.example", "https://b.example"}) { t.Fatalf("%+v", c) }
}
```
Update `helpers_test.go` first so the new tests compile:
```go
const testAdminToken = "bs_admin_testtoken0000000000000000"
func doAs(t *testing.T, srv *httptest.Server, token, method, path, body string) (int, string)
// do = doAs with testAdminToken; put = do + fail on non-2xx; newTestApp sets cfg.AdminToken = testAdminToken before newApp
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'TestCreateKey|TestAuth|TestRevoked|TestQueryKey|TestBootstrap|TestLastUsed|TestReply|TestConfigFromEnvAuth' ./...`
Expected: FAIL, `undefined: APIKey` / `a.auth undefined`.

- [ ] **Step 3: Implement `apikeys.go` + migration.** Append one element to `migrations`: `api_keys(id TEXT PRIMARY KEY, name TEXT NOT NULL, type TEXT NOT NULL, env TEXT NOT NULL DEFAULT '', projects TEXT NOT NULL, prefix TEXT NOT NULL, hash TEXT NOT NULL UNIQUE, created_at INTEGER NOT NULL, last_used_at INTEGER, revoked_at INTEGER)` (unix seconds, `projects` as JSON array). `CreateKey`: validates (name 1–100 chars; type is one of the three; server/client need `validKey(env)`; admin must have empty env; `projects` nil/empty → `["*"]`, elements `"*"` or `validKey`; admin → forced `["*"]`; violations wrap `ErrInvalid`), id = 8 random bytes hex, token per Global Constraints, `Prefix = token[:len("bs_"+type+"_")+4]`, INSERT, then add to the in-memory map. HTTP handlers on `*App` (`handleListKeys`, `handleCreateKey`, `handleRevokeKey`): `handleCreateKey` additionally checks env against `store.Envs()` and each non-`*` project against `store.Projects()` → `ErrInvalid` when unknown. `Keys()` lists revoked keys too, newest first, `LastUsedAt` = later of DB and in-memory value.

- [ ] **Step 4: Implement `auth.go`.** `Auth` holds `sync.RWMutex`, `byHash map[string]*keyEntry` (active keys only; `keyEntry` has the `APIKey` plus `lastUsed atomic.Int64` and a `dirty` flag), `adminHash [32]byte` (zero-value when no env token). `Authenticate`: token from `Authorization: Bearer`, else from `?key=` **only** when `r.URL.Path` ends `/stream`; hash it; env token via `subtle.ConstantTimeCompare`; otherwise map lookup; failure → `fmt.Errorf("%w: ...", ErrUnauthorized)`; hit marks `lastUsed`. `Require(types...)`: authenticate (→ 401); allow `KeyAdmin` always, otherwise key type must be in `types` (→ 403); for server/client principals, `r.PathValue("env")` non-empty and ≠ `p.Env` → 403; put principal in context; call next. `RevokeKey` sets `revoked_at` and deletes from the map under the lock in one step. `newAuth` loads active keys, starts a 60 s ticker goroutine calling `flushUsed`, applies the bootstrap rule (Global Constraints), logging with `log.Printf("bullship: created admin API key (shown once): %s", token)`. `// ponytail: lastUsed flush is best effort; a crash loses up to 60 s of last_used_at.`

- [ ] **Step 5: Wire** `Config{AdminToken string; CORSOrigins []string}` in `config.go` (`configFromEnv` splits, trims, drops empties); `App.auth`, built in `newApp` after `openDB`, closed in `App.Close`; `errors.go` `reply` maps `ErrUnauthorized`→401, `ErrForbidden`→403; in `App.Handler` wrap **every** `/api/` route in `a.auth.Require()` (admin only; Task 3 opens evaluate/stream) and register `GET|POST /api/api-keys`, `DELETE /api/api-keys/{id}`. The UI file server stays unauthenticated.

- [ ] **Step 6: Keep existing tests green.** Prior-milestone tests keep passing unchanged because `newTestApp`/`do`/`put` now send `testAdminToken`. Update B1's `openStream(t, srv, env, ctxJSON)` in `stream_test.go`: its own GET request must set `Authorization: Bearer ` + `testAdminToken` (otherwise every B1 `TestStream*` gets 401). Any other test that bypasses the helpers (grep `http.NewRequest`, `http.Get(`, `http.Post(` in `*_test.go`) gets the same header. Tests on a custom mux without `Require` (B1 heartbeat) need no change.

- [ ] **Step 7: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 8: Commit**

```bash
git add auth.go apikeys.go auth_test.go config.go config_test.go app.go errors.go migrate.go helpers_test.go '*_test.go'
git commit -m "feat(auth): API keys, bearer auth middleware, bootstrap admin key"
```

---

### Task 3: SDK routes for server/client keys, project scoping, CORS

**Files:**
- Modify: `app.go` (route wrappers, CORS wrap), `api_envs.go` (evaluate handlers), `stream.go` (`streamHandler`), `auth.go` (`corsMiddleware`)
- Test: `auth_test.go`, `helpers_test.go`

**Interfaces:**
- Consumes: `Auth.Require`, `principalFrom`, `Store.Config` (Tasks 1–2).
- Produces:
  - Routes `POST /api/environments/{env}/evaluate`, `POST …/evaluate/{key}`, `GET …/stream` wrapped in `Require(KeyServer, KeyClient)`.
  - Evaluate and stream handlers evaluate through `store.Config(env, principal.Projects)` (no principal in context, as in B1's custom-mux tests → `nil` = all). Single-flag evaluate of a flag outside the key's projects → 404.
  - `func corsMiddleware(origins []string, next http.Handler) http.Handler` in `auth.go`; applied around the whole mux in `Handler`.
  - Test helpers: `rawReq(t, srv, method, path, token string, hdr map[string]string) *http.Response` and `openSSE(t, srv, path string) (*bufio.Reader, context.CancelFunc)` (path includes `?key=`; reuse B1's `readEvent`).

- [ ] **Step 1: Write the failing tests**

```go
func mkKey(t *testing.T, srv *httptest.Server, body string) string // POST /api/api-keys as admin, returns token

func TestEnvBoundKeys(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	for _, typ := range []string{"server", "client"} {
		tk := mkKey(t, srv, `{"name":"k","type":"`+typ+`","env":"production"}`)
		for path, want := range map[string]int{
			"/api/environments/production/evaluate": 200, "/api/environments/production/evaluate/f": 200,
			"/api/environments/staging/evaluate": 403, "/api/environments/staging/evaluate/f": 403,
		} {
			if code, _ := doAs(t, srv, tk, "POST", path, `{}`); code != want { t.Fatalf("%s %s: %d", typ, path, code) }
		}
	}
}

func TestProjectScopedKeys(t *testing.T) {
	_, srv := newTestApp(t)
	// projects a, b; flags fa (a), fb (b), both enabled true in production
	tk := mkKey(t, srv, `{"name":"k","type":"client","env":"production","projects":["a"]}`)
	// evaluate-all → body `{"fa":true}`; evaluate/fa → 200; evaluate/fb → 404
	// openSSE(".../stream?key="+tk): first event ("flags", `{"fa":true}`); admin PUT fb state → no further event within 200 ms
}

func TestClientKeyStreamsViaQueryKey(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	tk := mkKey(t, srv, `{"name":"k","type":"client","env":"production"}`)
	r, cancel := openSSE(t, srv, "/api/environments/production/stream?key="+tk+"&context=%7B%7D")
	defer cancel()
	if ev, data, _ := readEvent(t, r); ev != "flags" || data != `{"f":false}` { t.Fatalf("%q %q", ev, data) }
	// no key → 401; client key on staging stream → 403
}

func TestCORS(t *testing.T) {
	_, srv := newTestApp(t, func(c *Config) { c.CORSOrigins = []string{"https://app.example"} })
	tk := mkKey(t, srv, `{"name":"k","type":"client","env":"production"}`)
	o := map[string]string{"Origin": "https://app.example"}
	// OPTIONS /api/environments/production/evaluate, allowed origin → 204, ACAO == origin, Allow-Headers contains "Authorization", Allow-Methods contains "POST"
	// same with Origin https://evil.example → no Access-Control-Allow-Origin header
	// POST evaluate with client key + allowed Origin → ACAO set; GET /api/environments/production/stream?key= → ACAO set
	// GET /api/flags with admin token + allowed Origin → no ACAO; OPTIONS /api/flags allowed origin → no ACAO
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'TestEnvBoundKeys|TestProjectScopedKeys|TestCORS' ./...`
Expected: FAIL (403 on evaluate for client/server keys; no CORS headers).

- [ ] **Step 3: Implement.** In `Handler`, wrap the three routes with `Require(KeyServer, KeyClient)`. Evaluate handlers and `streamHandler` read `principalFrom(r.Context())` and use `Config(env, p.Projects)`; the stream re-reads the config on every wake-up with the same projects. `corsMiddleware`: exact-match `Origin` against `origins`; applies only when the path is `/api/environments/{env}/evaluate`, `…/evaluate/{key}` or `…/stream` (segment check, no regexp needed); sets `Access-Control-Allow-Origin: <origin>` and `Vary: Origin`; for `OPTIONS` also sets `Allow-Headers: Authorization, Content-Type`, `Allow-Methods: GET, POST, OPTIONS`, `Max-Age: 600` and replies 204 without calling `next`. Other paths pass through untouched.

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add app.go api_envs.go stream.go auth.go auth_test.go helpers_test.go
git commit -m "feat(auth): env-bound server/client keys, project scoping, CORS"
```

---

### Task 4: Config and config-stream routes

**Files:**
- Modify: `stream.go` (extract shared loop, add `configStreamHandler`), `app.go` (routes), `api_envs.go` (config handler)
- Test: `stream_test.go`

**Interfaces:**
- Consumes: `Store.Config`, `Broker`, `Require(KeyServer)`, `openSSE`, `readEvent`.
- Produces:
  - `func configStreamHandler(st *Store, heartbeat time.Duration) http.HandlerFunc`: SSE `event: config`, `data: <eval.Config JSON on one line>`; once on connect, again after every change in that env.
  - Private `serveSSE(w http.ResponseWriter, r *http.Request, st *Store, heartbeat time.Duration, env, event string, snapshot func(projects []string) ([]byte, bool))`: the subscribe-before-snapshot / heartbeat / env-deleted loop extracted from B1's `streamHandler`; `streamHandler` and `configStreamHandler` both call it.
  - Routes `GET /api/environments/{env}/config` and `GET …/config/stream`, both `Require(KeyServer)`; unknown env → 404.

- [ ] **Step 1: Write the failing tests**

```go
func TestConfigRoute(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	server := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	client := mkKey(t, srv, `{"name":"c","type":"client","env":"production"}`)
	code, body := doAs(t, srv, server, "GET", "/api/environments/production/config", "")
	var c eval.Config
	json.Unmarshal([]byte(body), &c)
	if code != 200 || c.Version < 1 || !c.Flags["f"].Enabled { t.Fatalf("%d %s", code, body) }
	if code, _ := doAs(t, srv, client, "GET", "/api/environments/production/config", ""); code != 403 { t.Fatal(code) }
	if code, _ := do(t, srv, "GET", "/api/environments/nope/config", ""); code != 404 { t.Fatal(code) }
}

func TestConfigScopedToKeyProjects(t *testing.T) // projects a,b + flags fa,fb; server key projects ["a"] → config has only "fa"

func TestConfigStreamSnapshotThenUpdate(t *testing.T) {
	// server key; openSSE(".../config/stream?key="+tk): event "config", Version v1
	// admin PUT state → next event "config" with Version > v1 and flag enabled
	// client key on config/stream → 403
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'TestConfig(Route|Scoped|Stream)' ./...`
Expected: FAIL (routes unregistered → 404/UI response).

- [ ] **Step 3: Implement** the extraction, `configStreamHandler`, the config handler (`reply(w, cfg, nil)` or 404 via `ErrNotFound`) and the two routes. `streamHandler` keeps its signature and B1 behaviour.

- [ ] **Step 4: Run to verify pass** (all B1 `TestStream*` must still pass)

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add stream.go app.go api_envs.go stream_test.go
git commit -m "feat(sdk): config and config-stream routes for server keys"
```

---

### Task 5: Go SDK (`sdk/go`)

**Files:**
- Create: `sdk/go/client.go`, `sdk/go/client_test.go`

**Interfaces:**
- Consumes: `eval.Config` (Task 1) and the wire format of Task 4 routes. The SDK imports only `eval` and the stdlib; it never imports `package main`.
- Produces (package `bullship`, import path `github.com/bullship/bullship/sdk/go`):
  - `type Options struct { URL, Key, Env string; HTTPClient *http.Client; PollInterval time.Duration; OnError func(error) }` (`PollInterval` default 30 s, `HTTPClient` default `&http.Client{}` with no overall timeout; `OnError` is optional and receives fetch/stream errors)
  - `func New(ctx context.Context, o Options) (*Client, error)`: validates (`URL`, `Key`, `Env` non-empty → error), starts the background goroutine, returns immediately. Cancelling `ctx` equals `Close`.
  - `func (c *Client) Bool(key string, ctx map[string]any, def bool) bool`: `def` unless the flag exists, config is ready and the value is a JSON bool.
  - `func (c *Client) Value(key string, ctx map[string]any) (json.RawMessage, string, bool)`: before first config `nil, "not_ready", false`; unknown flag `nil, "not_found", false`; else the `eval.Config.Evaluate` result.
  - `func (c *Client) Ready() <-chan struct{}`: closed after the first config is applied.
  - `func (c *Client) Close() error`: idempotent; stops the goroutine and closes the stream.

- [ ] **Step 1: Write the failing tests** in `client_test.go`. Helper `fakeServer(t)` serves with `httptest.NewServer`: `GET /api/environments/production/config` (checks `Authorization: Bearer k`, else 401; counts hits; returns the current `eval.Config` JSON) and `GET …/config/stream` (checks the header; writes the current config as `event: config`, then forwards configs pushed on a channel; if `dropStream` is set it returns 500 instead; records `r.Context().Done()` into a channel).

```go
func cfgWith(version int64, enabled bool) *eval.Config // flag "f": Enabled=true, Default=false, rule country=PL → value `enabled`

func TestBeforeReadyReturnsNotReady(t *testing.T) // server holds the first response until released: Value("f",nil) == (nil,"not_ready",false); Bool("f",nil,true) == true; after release and <-Ready(): Bool("f", {"country":"PL"}, false) == true
func TestStreamUpdateApplied(t *testing.T)        // push cfgWith(2,false) → within 2 s Bool("f", PL ctx) flips to false (poll every 10 ms)
func TestFallsBackToPolling(t *testing.T)         // stream returns 500, PollInterval 20 ms, config route changed server-side → Bool flips within 2 s and config route hit count > 1
func TestUnknownFlag(t *testing.T)                // Value("zzz") == (nil, "not_found", false); Bool("zzz", nil, true) == true
func TestBoolNormalizesContext(t *testing.T)      // flag rule {attr age, op gt, value 18}; Bool("f", map[string]any{"age": 30}, false) == true (int in the Go map)
func TestBadKeyReportsError(t *testing.T)         // Key "wrong": OnError receives an error mentioning 401 within 2 s; Ready() never closes; Close() returns nil
func TestCloseStopsStream(t *testing.T)           // after Close(), the fake stream's request context is cancelled within 1 s; second Close() is nil
func TestNewValidates(t *testing.T)               // empty URL / Key / Env → error
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./sdk/go/...`
Expected: FAIL, `undefined: New`.

- [ ] **Step 3: Implement `client.go`.** Config lives in an `atomic.Pointer[eval.Config]`. Loop run by the single goroutine:
```
for ctx not done:
    err := consumeStream()     // GET stream with Bearer header; parse SSE with bufio.Reader.ReadString('\n'),
                               // apply each `event: config` payload; first apply closes Ready (sync.Once)
    report err via OnError (skip when ctx done)
    if cfg, err := fetchConfig(); err == nil { apply } else { report }
    sleep PollInterval (select on ctx.Done)
```
Non-200 responses become errors like `fmt.Errorf("bullship: %s returned %d", path, code)`. No version comparison (server versions restart at 1). `Value`/`Bool` normalise the caller's context by a JSON marshal/unmarshal round trip into `map[string]any` so `int` becomes `float64`, exactly as the server sees it. `// ponytail: same Go module as the server, so go get pulls server deps; split into its own module when SDK adoption justifies it.`

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add sdk/go
git commit -m "feat(sdk): Go SDK with local evaluation, config stream and polling fallback"
```

---

### Task 6: TypeScript SDK (`sdk/js`)

**Files:**
- Create: `sdk/js/package.json`, `sdk/js/tsconfig.json`, `sdk/js/src/index.ts`, `sdk/js/test/client.test.ts`
- Modify: `.gitignore` (append `sdk/js/node_modules`, `sdk/js/dist`)

**Interfaces:**
- Consumes: `GET /api/environments/{env}/stream?key=&context=` (B1 route, authenticated by Task 3), event `flags` with the evaluated map.
- Produces: package `@bullship/sdk` (`"type": "module"`, `"main"/"exports"` → `dist/index.js`, scripts `test: vitest run`, `build: tsc`; devDeps `vitest`, `typescript`, `@types/node`):
```ts
export type Context = Record<string, unknown>
export interface Options { url: string; key: string; env: string; context?: Context; reconnectMs?: number /* 1000 */ }
export class BullshipClient {
  constructor(o: Options)                       // connects immediately
  ready(): Promise<void>                        // resolves after first event; rejects on 401/403/404
  isEnabled(key: string): boolean               // value === true
  getValue<T>(key: string, fallback: T): T      // fallback when key absent
  setContext(ctx: Context): void                // drops the connection, reconnects with the new context; old values kept until the new snapshot
  on(event: 'change', fn: (values: Record<string, unknown>) => void): () => void  // fires when the map differs from the previous one, including the first snapshot; returns unsubscribe
  close(): void
}
```

- [ ] **Step 1: Write the failing tests** in `client.test.ts` against a `node:http` server started in `beforeEach` (records request URLs; lets the test push SSE events and drop connections):

```ts
test('first snapshot makes the client ready', async () => { /* server sends event: flags {"f":true,"n":3}; await c.ready(); isEnabled('f') === true; getValue('n', 0) === 3; getValue('missing','x') === 'x'; isEnabled('n') === false */ })
test('stream request carries key and context in the query', async () => { /* url has key=bs_client_x and context={"country":"PL"} (decoded) */ })
test('change event fires for the first snapshot and for updates only when different', async () => { /* send {"f":true}, {"f":true}, {"f":false} → 2 calls */ })
test('setContext reconnects with the new context', async () => { /* second request has the new context; old connection closed server-side */ })
test('ready rejects on 401', async () => { /* server replies 401 → await expect(c.ready()).rejects.toThrow(/401/) */ })
test('reconnects after the server drops the stream', async () => { /* destroy socket; with reconnectMs 20 a second request arrives and a new event updates values */ })
test('close stops reconnecting', async () => { /* after close() and a drop, no further request within 100 ms */ })
```

- [ ] **Step 2: Run to verify failure**

Run: `cd sdk/js && npm install && npm test`
Expected: FAIL, cannot resolve `../src/index`.

- [ ] **Step 3: Implement `src/index.ts`.** Do not use `EventSource` (absent in Node 20): `fetch` with an `AbortController`, read `response.body` through a `TextDecoder` stream, split events on blank lines, handle `event:`/`data:` lines and ignore `:` comments. 401/403/404 are permanent (reject `ready()`, stop retrying); network errors and stream end retry after `reconnectMs`. `// ponytail: fixed reconnect delay, no jitter or backoff.`

- [ ] **Step 4: Run to verify pass**

Run: `cd sdk/js && npm test && npm run build`
Expected: all tests PASS, `dist/index.js` emitted.

- [ ] **Step 5: Commit**

```bash
git add sdk/js .gitignore
git commit -m "feat(sdk): TypeScript SDK with remote evaluation over the flag stream"
```

---

### Task 7: UI login and API keys page

**Files:**
- Create: `web/src/pages/Login.svelte`, `web/src/pages/ApiKeys.svelte`
- Modify: `web/src/api.ts`, `web/src/App.svelte`, `web/src/mock.ts` (remove the API keys table)

**Interfaces:**
- Consumes: `GET|POST /api/api-keys`, `DELETE /api/api-keys/{id}`, existing `api.ts` environment list function, M1 page-component rendering in `App.svelte`.
- Produces in `api.ts`: `getToken(): string | null`, `setToken(t: string): void`, `clearToken(): void` (localStorage key `bullship_token`); the shared fetch wrapper adds `Authorization: Bearer <token>` and, on a 401, calls `clearToken()` then every callback registered with `onUnauthorized(fn: () => void): void`; `type ApiKey` (fields as the Go JSON tags), `listKeys(): Promise<ApiKey[]>`, `createKey(b: {name: string; type: 'admin'|'server'|'client'; env?: string; projects?: string[]}): Promise<{key: ApiKey; token: string}>`, `revokeKey(id: string): Promise<void>`.

- [ ] **Step 1: `api.ts`**: token helpers, header injection, 401 handling, key functions as above.
- [ ] **Step 2: `Login.svelte`**: one password-type input "Admin token" and a "Sign in" button. It stores the token, calls `listKeys()` to validate and emits `onsuccess`; on failure it clears the token and shows "Invalid token".
- [ ] **Step 3: `ApiKeys.svelte`**: table (Name, Type, Env, Projects, Prefix, Created, Last used, Status, Revoke button; revoked rows show "Revoked" and no button). Create form: name, type select, env select (from the environments list; disabled when type is `admin`), projects text input defaulting to `*` (comma separated). After create, a banner shows the full token with a Copy button and the text "Shown once. Store it now."; dismissing it removes the token from state.
- [ ] **Step 4: `App.svelte`**: `let authed = $state(!!getToken())`; `onUnauthorized(() => authed = false)`; when not authed render `Login` instead of the shell; header gets a "Sign out" button (`clearToken()`, `authed = false`); the "API keys" menu entry renders `ApiKeys`. Remove the mock API keys table from `mock.ts`.
- [ ] **Step 5: Gates**

Run: `cd web && npm run check && npm run build && cd .. && go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 6: Browser smoke** against `cd web && npm run build && cd .. && BULLSHIP_ADMIN_TOKEN=bs_admin_smoke BULLSHIP_DB=$(mktemp -d)/s.db go run .`, open `http://localhost:8080`:
  1. The Login screen shows. Enter `wrong` → "Invalid token". Enter `bs_admin_smoke` → the app shell with Flags appears.
  2. API keys → Create: name `be`, type `server`, env `production` → banner shows a token starting `bs_server_`; the table gets a row with the 14-character prefix and Status "Active".
  3. Reload the page → still signed in. Dismiss the banner → the full token is gone everywhere on the page.
  4. Revoke the row → Status "Revoked", button gone. Type `admin` disables the env select.
  5. Sign out → Login screen. `curl -i localhost:8080/api/flags` → `401`.

- [ ] **Step 7: Commit**

```bash
git add web/src
git commit -m "feat(ui): admin token login and live API keys page"
```

---

### Task 8: Docs

**Files:**
- Modify: `docs/arc42.md`, `docs/superpowers/specs/2026-10-20-core-milestones-m2-m5-design.md`

- [ ] **Step 1: `docs/arc42.md`**: §3.2 replace "No authentication yet" with the bearer-key interface (+ config/config-stream, CORS, `BULLSHIP_ADMIN_TOKEN`, `BULLSHIP_CORS_ORIGINS`); §5.2 block rows for `eval/` (shared evaluation + `Config`), `auth.go`/`apikeys.go`, `sdk/go`, `sdk/js`, `pages/Login.svelte`, `pages/ApiKeys.svelte`; new §6 runtime view "Authenticating a request" (token → hash → map → `Require` type + env check → principal in context) and "SDK config sync" (config stream, polling fallback); §8 Security row (hashed keys, shown once, `?key=` only on stream routes, CORS allow-list); §9 ADR rows: shared `eval` package, hashed in-memory key map, TS SDK over fetch not EventSource, Go SDK in same module (ADR 8, OpenFeature, stays open); §10.1 mark Security as implemented; §11 close "Open write API" and add risks: revoked key keeps an already open stream until it reconnects, config version resets on restart; glossary: API key, principal, `eval.Config`.
- [ ] **Step 2: Spec status**: add `> **M2 status: IMPLEMENTED**` as the first line under the `## M2` heading in the M2–M5 spec.
- [ ] **Step 3: Gates**

Run: `go vet ./... && go test -race ./... && (cd sdk/js && npm test)`
Expected: PASS

- [ ] **Step 4: Commit**

```bash
git add docs/arc42.md docs/superpowers/specs/2026-10-20-core-milestones-m2-m5-design.md
git commit -m "docs: arc42 and spec status for M2 auth, API keys, SDKs"
```

---

## Contract deviations

All additive; the index's M2 section should list them:
- `Options` (Go SDK) gains `OnError func(error)`, so a wrong key or unreachable server is observable instead of looking like a permanent `not_ready`.
- `(*Auth).Close() error` and `(*Auth).flushUsed(ctx) error` are added (flush loop lifecycle); `App.Close` calls `Close`.
- `Require(types...)` semantics pinned: admin always passes, `Require()` = admin only; env check applies to server/client principals.
- `APIKey` gets JSON tags `id,name,type,env,projects,prefix,created_at,last_used_at,revoked_at`; `POST /api/api-keys` returns `{"key": APIKey, "token": string}`.
- `reply` maps `ErrUnauthorized`→401 and `ErrForbidden`→403 (index says "reply: 401, 403" but `errors.go` is an M1 file).
- Bootstrap rule counts only *active* admin keys, so revoking the last one and restarting recovers access.
- `api.ts` gains `getToken/setToken/clearToken/onUnauthorized/listKeys/createKey/revokeKey`; `streamHandler` now reads the principal from the request context to scope projects.
