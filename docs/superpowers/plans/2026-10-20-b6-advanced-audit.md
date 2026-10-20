# B6 Advanced Audit, Timeline and Scheduler Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every audit event carries the object before and after the change plus the client IP and user agent, can be filtered, paged and exported as NDJSON, is purged by a retention setting, and is shown as a per-flag timeline with a JSON diff. The same milestone introduces the single durable scheduler that B7, B8 and B10 reuse.

**Architecture:** `scheduler.go` has one goroutine, a `jobs` table for durable one-shot jobs (job body and its status update commit in one transaction) and in-memory periodic tasks (`Every`). Time is injected, so tests drive it with a fake clock through a private `tick`. Request metadata (IP, UA) rides the request context from an outermost middleware to `recordEvent`. `recordEvent` refuses `*.updated|deleted|revoked` events that did not declare `Before`, so a forgotten call site fails loudly in tests.

**Tech Stack:** Go stdlib (`net/netip`, `net/http`, `database/sql`), `modernc.org/sqlite` (existing), plain `testing`; Svelte 5 + TypeScript UI; `node --test` for the one pure-TS diff helper.

**Spec:** [docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md](../specs/2026-10-20-beyond-unleash-oss-design.md) §6 B6 and §7 decision 11; contract: [milestones index](2026-10-20-milestones-index.md) "B6: produces". Builds on M4's audit log ([core milestones spec](../specs/2026-10-20-core-milestones-m2-m5-design.md) M4).

**Precondition:** Every earlier row of the index has merged, M4 and B4 in particular. Before Task 2 read `audit.go` and `authz.go`: the `events` columns (assumed snake_case of the `Event` fields: `id, at, actor_type, actor_id, actor_name, type, project, env, flag, data`), the encoding of `at`, the JSON tags on `Event` and the route guard on `GET /api/events` are M4's and are reused as-is. The tests assume `GET /api/events` returns a JSON array of `Event`, and that `App` has fields `store`, `auth` (M2), `authz` (B4).

## Global Constraints

- No new Go dependencies; no new npm runtime dependencies.
- Schema changes are **appended elements** of `migrations`; never edit existing ones (index rule).
- With `SetMaxOpenConns(1)`, a job handler runs inside a transaction that holds the only connection. It MUST use the `tx` it is given and never `s.db`/`Store` methods that open their own transaction.
- Retention: `audit_retention_days`, default 365, `0` = keep forever; purge once a day.
- Client IP: `X-Forwarded-For` is honoured only when the peer address is inside `BULLSHIP_TRUSTED_PROXIES` (comma-separated CIDRs); otherwise the remote address.
- Export: `GET /api/events/export?from=&to=` streams NDJSON.
- Errors are plain text via `http.Error`; status only from the sentinel errors.
- Gates for every task: `go vet ./... && go test -race ./...`; UI tasks also `cd web && npm run check && npm run build`.
- Known ceilings get a `ponytail:` comment.

## Review Focus

1. A job whose handler fails or panics must roll back everything the handler wrote, be marked `failed` with the message, and not stop the scheduler or run again. `TestSchedulerFailureRollsBack`, `TestSchedulerRecoversPanic` (Task 1).
2. Jobs that fell due while the server was down must run on start, once, in due order. `TestSchedulerRunsOverdueOnStart` (Task 1).
3. `X-Forwarded-For` from an untrusted peer must never be believed, and a spoofed leftmost entry behind a trusted proxy must not win. `TestClientIP` (Task 2).
4. A forgotten `Before` at an update/delete call site must not ship silently. `TestRecordEventRequiresBefore` (Task 3).
5. A slow export client must not hold the single DB connection, which would block every writer. Export reads in keyset batches and closes each result set before writing (Task 4, `TestExportSpansBatches`).
6. Retention `0` must keep everything, and a negative or fractional value must be rejected. `TestPurgeAudit`, `TestRetentionValidation` (Task 5).

---

### Task 1: Scheduler

**Files:**
- Create: `scheduler.go`
- Modify: `migrate.go` (append one migration), `app.go` (field `sched`, `now`, start/stop)
- Test: `scheduler_test.go`

**Interfaces:**
- Consumes: `openDB`, `migrations` (B2), `ErrNotFound`, `ErrConflict` (M1).
- Produces (exactly the index contract):
  - `func newScheduler(db *sql.DB, now func() time.Time) *Scheduler`
  - `func (s *Scheduler) Handle(kind string, fn func(ctx context.Context, tx *sql.Tx, ref string) error)`
  - `func (s *Scheduler) Schedule(ctx context.Context, tx *sql.Tx, kind, ref string, due time.Time) (int64, error)`
  - `func (s *Scheduler) Cancel(ctx context.Context, tx *sql.Tx, id int64) error` (`ErrNotFound` for an unknown id, `ErrConflict` when not `pending`)
  - `func (s *Scheduler) Every(name string, interval time.Duration, fn func(ctx context.Context) error)` (re-registering a name replaces it; first run is at `Start`, then every `interval`; errors are logged, never fatal)
  - `func (s *Scheduler) Start(ctx context.Context)` (starts the one goroutine, returns immediately)
  - Private: `tick(ctx) time.Time` (runs everything due, returns the next wake time), `poke()`, `wait()` (blocks until the goroutine exited).
  - `App` gains `sched *Scheduler` and `now func() time.Time` (default `time.Now`). `newApp` builds `sched` with `func() time.Time { return a.now() }`, registers handlers, then calls `Start` last; `Close` cancels the scheduler context and calls `wait()` before closing the DB.
  - Table `jobs(id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, ref TEXT NOT NULL, due_at INTEGER NOT NULL /* unix ms */, state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','done','failed','cancelled')), error TEXT NOT NULL DEFAULT '')` plus index `(state, due_at)`.

- [ ] **Step 1: Write the failing tests** in `scheduler_test.go`. Helpers: `fakeClock{mu sync.Mutex; t time.Time}` with `Now() time.Time` and `Advance(d)`; `newSchedForTest(t) (*Scheduler, *sql.DB, *fakeClock)` using `openDB(filepath.Join(t.TempDir(), "s.db"))`, clock starting `2026-01-01T00:00:00Z`; `jobState(t, db, id) (state, errMsg string)`; `db.Exec("CREATE TABLE scratch(v TEXT)")` where a test needs a write to roll back or commit.

```go
func TestSchedulerRunsDueJobOnce(t *testing.T) {
	s, db, clk := newSchedForTest(t)
	var got []string
	s.Handle("k", func(ctx context.Context, tx *sql.Tx, ref string) error { got = append(got, ref); return nil })
	tx, _ := db.Begin()
	id, err := s.Schedule(context.Background(), tx, "k", "r1", clk.Now().Add(time.Hour))
	if err != nil { t.Fatal(err) }
	tx.Commit()
	s.tick(context.Background())
	if len(got) != 0 { t.Fatalf("ran early: %v", got) }
	clk.Advance(time.Hour)
	s.tick(context.Background()); s.tick(context.Background())
	if len(got) != 1 || got[0] != "r1" { t.Fatalf("got %v, want [r1] once", got) }
	if st, _ := jobState(t, db, id); st != "done" { t.Fatalf("state %q, want done", st) }
}
```

Further tests, each with these exact assertions:
- `TestSchedulerRunsOverdueOnStart`: three jobs due at −3h, −1h, −2h (schedule with the clock moved forward 3 h so they are past); handler appends `ref`; `s.Start(ctx)`, wait on a channel closed by the third handler call (2 s timeout), `cancel()`, `s.wait()`; order is `["a","c","b"]` for refs a(−3h) b(−1h) c(−2h), i.e. by `due_at` then id.
- `TestSchedulerFailureRollsBack`: handler inserts `'x'` into `scratch` then returns `errors.New("boom")`; after `tick`: `scratch` has 0 rows, job state `failed`, error `"boom"`; a second `tick` does not call the handler again.
- `TestSchedulerRecoversPanic`: handler panics `"kaboom"`; `tick` returns normally, state `failed`, error contains `kaboom`; a second job scheduled afterwards still runs.
- `TestSchedulerUnknownKindFails`: job of kind `"nope"` → `failed`, error `no handler for kind "nope"`.
- `TestSchedulerSuccessCommitsAtomically`: handler inserts into `scratch`, returns nil → `scratch` 1 row and state `done`.
- `TestSchedulerCancel`: cancel a pending job → state `cancelled`, never runs after due time; cancelling it again → `errors.Is(err, ErrConflict)`; `Cancel(…, 9999)` → `ErrNotFound`.
- `TestSchedulerScheduleRollsBackWithCaller`: `Schedule` inside a tx that is rolled back leaves no row.
- `TestSchedulerEvery`: `Every("x", time.Hour, fn)` counting calls; `tick` → 1; `tick` again → 1; `Advance(59m)`, `tick` → 1; `Advance(1m)`, `tick` → 2. An erroring `fn` does not stop later runs.
- `TestSchedulerNextWake`: with one pending job due in 10 min and no periodic tasks `tick` returns `clk.Now().Add(10*time.Minute)`; with nothing pending it returns `clk.Now().Add(time.Minute)` (the idle cap).
- `TestSchedulerStartWakesOnSchedule`: `Start`; then `Schedule` a job due now inside a committed tx; the handler runs within 2 s without any clock advance (proves `poke` from `Schedule`). Cleanup cancels and `wait()`s.

- [ ] **Step 2: Run to verify failure**

Run: `go test -run TestScheduler ./...`
Expected: FAIL, `undefined: newScheduler` (and no `jobs` table).

- [ ] **Step 3: Append the `jobs` migration** to `migrations` in `migrate.go` (DDL above).

- [ ] **Step 4: Implement `Scheduler`** in `scheduler.go` with the signatures above. Decisions the tests do not pin:
  - `Schedule` stores `due.UnixMilli()`, then `poke()`s (non-blocking send on a `chan struct{}` of size 1). A poke before commit is harmless: the worker's query waits for the single connection.
  - `tick`: first the periodic tasks whose `next` is zero or `<= now` (run with `ctx`, set `next = now + interval`, log errors), then jobs. Each job runs as: `BeginTx`, `SELECT id, kind, ref FROM jobs WHERE state='pending' AND due_at <= ? ORDER BY due_at, id LIMIT 1` **inside that tx**, no row → rollback and stop; call the handler under `defer recover` (a panic becomes an error); on success `UPDATE jobs SET state='done'` and commit; on error roll back, then a second tx `UPDATE jobs SET state='failed', error=?`. If marking fails, log and return `now + 5s` so the loop cannot spin.
  - `tick` returns the earliest of: the next periodic `next`, `MIN(due_at)` over pending jobs, and `now + 1 minute` (`ponytail:` the cap exists because the fake/real clock may jump; also bounds idle wakeups).
  - `Start` runs `for { next := tick(ctx); wait on time.NewTimer(max(0, next - now())), the wake channel, or ctx.Done() }` in one goroutine and closes a `done` channel on exit. Handlers must be registered before `Start` (`ponytail:` later registration is allowed but jobs already due for an unregistered kind are failed).
  - Document on `Handle`: the handler MUST only use the given `tx`.

  In `app.go`: add the fields, build and `Start` in `newApp` after every handler/`Every` registration, and cancel + `wait()` in `Close` before `db.Close()`.

- [ ] **Step 5: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add scheduler.go scheduler_test.go migrate.go app.go
git commit -m "feat: durable scheduler with periodic tasks"
```

---

### Task 2: Request metadata and trusted proxies

**Files:**
- Create: `audit_meta.go`
- Modify: `config.go`, `app.go` (`Handler` wraps the mux), `audit.go` (`Event`, `recordEvent`, row scan), `migrate.go` (append one migration), `authz.go` (login handler IP source)
- Test: `audit_meta_test.go`

**Interfaces:**
- Consumes: `Config`, `configFromEnv` (M1); `Event`, `recordEvent` (M4); `Authz.Login`, `Authz.LoginHistory` (B4); `newTestApp(t, opts ...func(*Config))` (M1).
- Produces:
  - `func clientIP(r *http.Request, trusted []netip.Prefix) string`
  - `func withRequestMeta(ctx context.Context, ip, ua string) context.Context`
  - `func requestMetaFrom(ctx context.Context) (ip, ua string)` (private)
  - `func parsePrefixes(s string) ([]netip.Prefix, error)`: comma list, spaces trimmed, empty entries skipped; a bare IP becomes `/32` or `/128`.
  - `Config.TrustedProxies []netip.Prefix`, filled by `configFromEnv` from `BULLSHIP_TRUSTED_PROXIES` (`log.Fatalf` on an invalid entry; `ponytail:` startup-only).
  - `Event` gains `Before json.RawMessage` (`json:"before"`), `IP string` (`json:"ip"`), `UserAgent string` (`json:"user_agent"`). Columns added by the migration: `before TEXT NULL`, `ip TEXT NOT NULL DEFAULT ''`, `user_agent TEXT NOT NULL DEFAULT ''`, and indexes `events(flag, id)`, `events(project, id)`, `events(env, id)`.
  - `recordEvent` fills `IP`/`UserAgent` from the context (empty for system events); user agent is truncated to 256 bytes.

- [ ] **Step 1: Write the failing tests** in `audit_meta_test.go`. Private helper `doHdr(t, srv, method, path, body string, h map[string]string) (int, string)`: like `do`, sends `Authorization: Bearer ` + `testAdminToken`, plus the headers in `h`.

```go
func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("192.168.1.1/32")}
	tests := []struct{ name, remote string; xff []string; trusted []netip.Prefix; want string }{
		{"untrusted peer ignores header", "203.0.113.9:5555", []string{"1.2.3.4"}, trusted, "203.0.113.9"},
		{"trusted peer uses header", "10.0.0.2:1", []string{"1.2.3.4"}, trusted, "1.2.3.4"},
		{"rightmost untrusted wins over spoofed left", "10.0.0.2:1", []string{"9.9.9.9, 1.2.3.4, 10.0.0.5"}, trusted, "1.2.3.4"},
		{"multiple header lines are joined", "10.0.0.2:1", []string{"9.9.9.9", "1.2.3.4"}, trusted, "1.2.3.4"},
		{"no header", "10.0.0.2:1", nil, trusted, "10.0.0.2"},
		{"garbage header", "10.0.0.2:1", []string{"garbage"}, trusted, "10.0.0.2"},
		{"all hops trusted gives leftmost", "10.0.0.2:1", []string{"10.0.0.7, 10.0.0.5"}, trusted, "10.0.0.7"},
		{"ipv6 peer", "[2001:db8::1]:80", nil, nil, "2001:db8::1"},
		{"4in6 peer is unmapped", "[::ffff:10.0.0.2]:1", []string{"1.2.3.4"}, trusted, "1.2.3.4"},
		{"no trusted list", "10.0.0.2:1", []string{"1.2.3.4"}, nil, "10.0.0.2"},
		{"peer without port", "10.0.0.2", []string{"1.2.3.4"}, trusted, "1.2.3.4"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tc.remote
			for _, v := range tc.xff { r.Header.Add("X-Forwarded-For", v) }
			if got := clientIP(r, tc.trusted); got != tc.want { t.Fatalf("got %q, want %q", got, tc.want) }
		})
	}
}

func TestParsePrefixes(t *testing.T) // "10.0.0.0/8, 192.168.1.1 ,,::1" → 3 prefixes (10.0.0.0/8, 192.168.1.1/32, ::1/128); "" → none; "nope" and "10.0.0.0/33" → error

func TestEventRecordsIPAndUserAgent(t *testing.T) {
	trust := func(c *Config) { c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")} }
	_, srv := newTestApp(t, trust)
	code, _ := doHdr(t, srv, "PUT", "/api/flags/f", `{"description":"x"}`,
		map[string]string{"X-Forwarded-For": "198.51.100.7", "User-Agent": "bs-test/1"})
	if code/100 != 2 { t.Fatal(code) }
	e := latestEvent(t, srv, "flag.created")
	if e.IP != "198.51.100.7" || e.UserAgent != "bs-test/1" { t.Fatalf("ip=%q ua=%q", e.IP, e.UserAgent) }
}

func TestEventIgnoresForwardedForWhenPeerUntrusted(t *testing.T) // newTestApp without trust: same request → e.IP == "127.0.0.1"
func TestEventUserAgentTruncated(t *testing.T)                   // 300-byte UA → len(e.UserAgent) == 256
func TestSystemEventHasNoIP(t *testing.T)                        // app.db: begin tx, recordEvent(context.Background(), tx, Event{Type:"flag.created", Flag:"s"}), commit → stored ip == "" and actor_type == "system"
func TestLoginHistoryUsesClientIP(t *testing.T)                  // trusted 127.0.0.0/8; app.authz.CreateUser(ctx,"u@x.io","U","correct-horse-battery","viewer"); POST /auth/login wrong password with XFF 198.51.100.7 → app.authz.LoginHistory(1, time.Now().Add(time.Minute))[0].IP == "198.51.100.7"
```

`latestEvent(t, srv, typ string) Event`: `GET /api/events?limit=200`, first event of that type.

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'TestClientIP|TestParsePrefixes|TestEvent|TestSystemEvent|TestLoginHistoryUsesClientIP' ./...`
Expected: FAIL, `undefined: clientIP`.

- [ ] **Step 3: Implement** in `audit_meta.go`:
  - `clientIP`: parse the peer from `r.RemoteAddr` (`netip.ParseAddrPort`, fall back to `ParseAddr`; `Unmap()`); if it is not in `trusted`, return the peer text. Else join all `X-Forwarded-For` header values with `,`, split, trim, and walk **right to left** returning the first entry that parses and is not trusted; an unparsable entry stops the walk and returns the peer text; if every hop is trusted return the leftmost parsed entry; no header returns the peer text. Return `addr.String()`. An unparsable `RemoteAddr` returns it verbatim.
  - Context key + `withRequestMeta` / `requestMetaFrom`.
  - `(*App).metaMiddleware(next http.Handler) http.Handler`: `ctx := withRequestMeta(r.Context(), clientIP(r, a.cfg.TrustedProxies), r.UserAgent())`. `Handler()` returns the mux wrapped by it as the **outermost** layer so auth middleware sees it.
  - Replace whatever B4's login handler uses for the IP argument of `Authz.Login` with `clientIP(r, a.cfg.TrustedProxies)`.
  - `recordEvent`/row scan/`Event` in `audit.go` for the new columns (`Before` scans through `sql.NullString`, nil when NULL; JSON encodes as `null`).

- [ ] **Step 4: Append the migration** (columns + indexes above) in `migrate.go`.

- [ ] **Step 5: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add audit_meta.go audit_meta_test.go config.go app.go audit.go migrate.go authz.go
git commit -m "feat: record client IP and user agent on audit events"
```

---

### Task 3: Before-capture on every update event

**Files:**
- Modify: `audit.go` (`recordEvent` guard) and every file containing a `recordEvent(` call whose type ends in `.updated`, `.deleted` or `.revoked` (M4 set: `store.go`, `projects.go`, `segments.go`, `apikeys.go`; plus B3/B4/B5 sites such as `users.go`, `rbac.go`, `settings.go`, found by grep)
- Test: `audit_before_test.go`

**Interfaces:**
- Consumes: `recordEvent`, `Event.Before` (Task 2); the existing Store/Auth write methods.
- Produces:
  - Rule enforced by `recordEvent`: when `e.Type` ends in `.updated`, `.deleted` or `.revoked` and `e.Before == nil`, return `fmt.Errorf("audit: %s event requires Before", e.Type)` (the surrounding tx rolls back). A site with no prior object passes `json.RawMessage("null")` explicitly. Later milestones (B7 on) follow the same rule.
  - Every such call site sets `Before` to the object as it was in the same tx before the write, serialised by the same function that produces `Data`.

- [ ] **Step 1: Write the failing tests** in `audit_before_test.go`.

```go
func TestRecordEventRequiresBefore(t *testing.T) {
	app, _ := newTestApp(t)
	for _, tc := range []struct{ typ string; before json.RawMessage; wantErr bool }{
		{"flag.updated", nil, true}, {"flag.deleted", nil, true}, {"apikey.revoked", nil, true},
		{"flag.updated", json.RawMessage("null"), false}, {"flag.created", nil, false}, {"env.created", nil, false},
	} {
		tx, _ := app.db.Begin()
		err := recordEvent(context.Background(), tx, Event{Type: tc.typ, Flag: "f", Before: tc.before})
		tx.Rollback()
		if (err != nil) != tc.wantErr { t.Fatalf("%s before=%s: err=%v, wantErr=%v", tc.typ, tc.before, err, tc.wantErr) }
	}
}

func TestUpdatesAndDeletesCarryBefore(t *testing.T) {
	app, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"one"}`)
	put(t, srv, "/api/flags/f", `{"description":"two"}`)
	e := latestEvent(t, srv, "flag.updated")
	if !strings.Contains(string(e.Before), `"one"`) || !strings.Contains(string(e.Data), `"two"`) { t.Fatalf("flag.updated before=%s data=%s", e.Before, e.Data) }

	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/environments/staging", `{"name":"Stage"}`)
	if e := latestEvent(t, srv, "env.updated"); !strings.Contains(string(e.Before), `Staging`) { t.Fatalf("env.updated before=%s", e.Before) }

	put(t, srv, "/api/projects/pay", `{"name":"Pay"}`)
	put(t, srv, "/api/projects/pay", `{"name":"Payments"}`)
	if e := latestEvent(t, srv, "project.updated"); !strings.Contains(string(e.Before), `"Pay"`) { t.Fatalf("project.updated before=%s", e.Before) }

	put(t, srv, "/api/segments/s1", `{"name":"Beta","conditions":[]}`)
	put(t, srv, "/api/segments/s1", `{"name":"Beta 2","conditions":[]}`)
	if e := latestEvent(t, srv, "segment.updated"); !strings.Contains(string(e.Before), `"Beta"`) { t.Fatalf("segment.updated before=%s", e.Before) }

	put(t, srv, "/api/environments/production/flags/f", `{"enabled":false,"default":false,"rules":[]}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":false,"rules":[]}`)
	if e := latestEvent(t, srv, "state.updated"); !strings.Contains(string(e.Before), `"enabled":false`) { t.Fatalf("state.updated before=%s", e.Before) }

	k, _, err := app.auth.CreateKey(context.Background(), "k", KeyServer, "production", nil)
	if err != nil { t.Fatal(err) }
	if code, _ := do(t, srv, "DELETE", "/api/api-keys/"+k.ID, ""); code/100 != 2 { t.Fatal(code) }
	if e := latestEvent(t, srv, "apikey.revoked"); !strings.Contains(string(e.Before), `"k"`) { t.Fatalf("apikey.revoked before=%s", e.Before) }

	do(t, srv, "DELETE", "/api/segments/s1", "")
	do(t, srv, "DELETE", "/api/flags/f", "")
	if e := latestEvent(t, srv, "flag.deleted"); !strings.Contains(string(e.Before), `"two"`) || string(e.Data) != "null" { t.Fatalf("flag.deleted before=%s data=%s", e.Before, e.Data) }
	if e := latestEvent(t, srv, "segment.deleted"); !strings.Contains(string(e.Before), `"Beta 2"`) { t.Fatalf("segment.deleted before=%s", e.Before) }

	for _, e := range listAllEvents(t, srv) {
		if strings.HasSuffix(e.Type, ".created") && len(e.Before) != 0 && string(e.Before) != "null" {
			t.Fatalf("%s must have null before, got %s", e.Type, e.Before)
		}
	}
}
```

`listAllEvents(t, srv) []Event`: pages `GET /api/events?limit=200&before=` until a short page. Add one assertion block per B3/B4/B5 `*.updated`/`*.deleted` event type found by the grep in Step 3 (same pattern: create, update, check `Before` has the old value).

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'TestRecordEventRequiresBefore|TestUpdatesAndDeletesCarryBefore' ./...`
Expected: FAIL (`recordEvent` accepts a nil `Before`; update events have a null `before`).

- [ ] **Step 3: Implement.**
  1. Add the guard to `recordEvent`.
  2. Run `grep -n 'recordEvent(' *.go` and list every call site. For each whose `Type` ends in `.updated`/`.deleted`/`.revoked`, read the prior object in the same tx before the write (or reuse the object the method already loaded), marshal it exactly as `Data` is marshalled, and set `Before`. API keys: never include the hash or secret in `Before` or `Data`. `state.updated` with no prior row and any other site with no prior object: `json.RawMessage("null")`.
  3. Never mutate `Before` after the in-memory update: capture it before the SQL write.

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS; every existing M1–B5 test still passes, which proves no call site was missed.

- [ ] **Step 5: Commit**

```bash
git add -A -- '*.go'
git commit -m "feat: capture before-state on every update and delete event"
```

---

### Task 4: Filters, cursor paging, NDJSON export

**Files:**
- Create: `audit_export.go`
- Modify: `audit.go` (`EventQuery`, `Events`, handler query parsing), `app.go` (route)
- Test: `audit_query_test.go`

**Interfaces:**
- Consumes: `Event`, `EventQuery{Limit, Before}`, `Store.Events` (M4); the guard M4/B5 put on `GET /api/events`.
- Produces:
  - `EventQuery` gains `Flag, Env, Project, Actor string; From, To time.Time; Cursor int64`. `Actor` matches `actor_id` or `actor_name` exactly. `From` inclusive, `To` exclusive. `Cursor` is an alias of `Before` (when both set, `Cursor` wins); results are newest first with `id < cursor`.
  - `func eventWhere(q EventQuery) (clause string, args []any)` (private, shared by list and export; the `at` comparison uses M4's encoding).
  - `GET /api/events?flag=&env=&project=&actor=&from=&to=&cursor=&limit=`: `from`/`to` are RFC3339, `cursor`/`limit` integers; any malformed value is 400 `ErrInvalid`. The response stays a JSON array; the next page is `cursor=<last element's id>` while `len == limit`.
  - `GET /api/events/export?from=&to=` (also honours the other filters): same guard as the list route, `Content-Type: application/x-ndjson`, `Content-Disposition: attachment; filename="bullship-audit.ndjson"`, one `Event` JSON per line, **oldest first**.
  - `var exportBatch = 500`; `func (s *Store) eventsAfter(q EventQuery, after int64, limit int) ([]Event, error)` (private; ascending, `id > after`, rows closed before it returns).

- [ ] **Step 1: Write the failing tests** in `audit_query_test.go`. Seed helper `seedEvents(t, srv)`: flags `a`, `b` (default project), env `staging`, project `pay`, flag `c` in `pay`, state writes for `a` in `production` and `staging`.

```go
func TestEventFilters(t *testing.T) {
	_, srv := newTestApp(t)
	seedEvents(t, srv)
	all := listEvents(t, srv, "limit=200")
	for _, tc := range []struct{ q string; ok func(Event) bool }{
		{"flag=a", func(e Event) bool { return e.Flag == "a" }},
		{"env=staging", func(e Event) bool { return e.Env == "staging" }},
		{"project=pay", func(e Event) bool { return e.Project == "pay" }},
		{"actor=" + url.QueryEscape(all[0].ActorID), func(e Event) bool { return e.ActorID == all[0].ActorID }},
		{"flag=a&env=production", func(e Event) bool { return e.Flag == "a" && e.Env == "production" }},
	} {
		got := listEvents(t, srv, tc.q+"&limit=200")
		want := 0
		for _, e := range all { if tc.ok(e) { want++ } }
		if len(got) == 0 || len(got) != want { t.Fatalf("%s: got %d, want %d", tc.q, len(got), want) }
		for _, e := range got { if !tc.ok(e) { t.Fatalf("%s: leaked %+v", tc.q, e) } }
	}
	if n := len(listEvents(t, srv, "actor=nobody")); n != 0 { t.Fatalf("actor=nobody → %d", n) }
}

func TestEventTimeRange(t *testing.T) // now := time.Now(); from=now+1h → 0; to=now-1h → 0; from=now-1h&to=now+1h → len(all); times RFC3339 via url.QueryEscape

func TestEventCursorPaging(t *testing.T) {
	_, srv := newTestApp(t)
	seedEvents(t, srv)
	all := listEvents(t, srv, "limit=200")
	var ids []int64
	cursor := int64(0)
	for {
		q := "limit=3"
		if cursor != 0 { q += "&cursor=" + strconv.FormatInt(cursor, 10) }
		page := listEvents(t, srv, q)
		for _, e := range page { ids = append(ids, e.ID) }
		if len(page) < 3 { break }
		cursor = page[len(page)-1].ID
	}
	if len(ids) != len(all) { t.Fatalf("paged %d, want %d", len(ids), len(all)) }
	for i := 1; i < len(ids); i++ { if ids[i] >= ids[i-1] { t.Fatalf("not strictly descending at %d: %v", i, ids) } }
}

func TestEventQueryErrors(t *testing.T) // each of from=yesterday, to=1, cursor=x, cursor=-1, limit=x, limit=0 → 400 on both /api/events and /api/events/export

func TestExportNDJSON(t *testing.T) // seeded; GET export → 200, Content-Type application/x-ndjson, Content-Disposition contains "bullship-audit.ndjson"; every line json-decodes into Event; ids ascending; line count == len(all); from=now+1h → empty body, still 200
func TestExportSpansBatches(t *testing.T) // exportBatch = 2 (restore with t.Cleanup); 7 flags created → export lines == len(all), ids ascending and unique across batch edges
func TestExportRequiresAuth(t *testing.T) // doAs(t, srv, "bad-token", "GET", "/api/events/export", "") → 401
```

`listEvents(t, srv, query string) []Event` GETs `/api/events?` + query and decodes the array (fails on non-200).

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'TestEvent|TestExport' ./...`
Expected: FAIL (filters ignored, export route falls through to the UI handler).

- [ ] **Step 3: Implement** `eventWhere`, extend `Store.Events` to use it, extend the handler's query parsing (reject malformed with `fmt.Errorf("%w: ...", ErrInvalid)`; keep M4's default and maximum `limit`; `limit=0` is invalid), add `eventsAfter` and the export handler in `audit_export.go`. The export handler parses and validates **before** writing headers, then loops `eventsAfter(q, after, exportBatch)`, encodes each event with `json.NewEncoder(w)`, flushes via `http.NewResponseController(w).Flush()` after each batch, stops on a write error or `r.Context().Done()`. It must not hold any DB result set while writing (`ponytail:` comment stating why: single connection). Register `GET /api/events/export` with the same guard as `GET /api/events`.

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add audit.go audit_export.go audit_query_test.go app.go
git commit -m "feat: audit event filters, cursor paging and NDJSON export"
```

---

### Task 5: Retention setting and daily purge

**Files:**
- Create: `audit_retention.go`
- Modify: `settings.go` (`settingDefs`), `app.go` (register `Every`)
- Test: `audit_retention_test.go`

**Interfaces:**
- Consumes: `settingDefs`, `settingDef`, `Store.Setting`, `Store.SetSetting` (B4); `App.now`, `App.sched` (Task 1); `Authz.Login`, `Authz.LoginHistory` (B4).
- Produces:
  - `settingDefs["audit_retention_days"] = settingDef{Default: 365, Validate: validRetention}`
  - `func validRetention(raw json.RawMessage) error`: integer in `[0, 36500]`, else an error wrapping `ErrInvalid`.
  - `func (a *App) purgeAudit(ctx context.Context) error`: reads the setting; `0` returns nil without deleting; otherwise deletes `events` and `login_events` older than `a.now() - days*24h` in one tx. It records no event itself.
  - `newApp` registers `a.sched.Every("audit.purge", 24*time.Hour, a.purgeAudit)` before `Start`.

- [ ] **Step 1: Write the failing tests** in `audit_retention_test.go`. Time travel without touching columns: events are recorded at real now; `app.now` is shifted forward before `purgeAudit`.

```go
func TestPurgeAudit(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ name, setting string; shift time.Duration; wantEvents bool }{
		{"default keeps 364 days", "", 364 * 24 * time.Hour, true},
		{"default purges 366 days", "", 366 * 24 * time.Hour, false},
		{"30 days keeps 29", "30", 29 * 24 * time.Hour, true},
		{"30 days purges 31", "30", 31 * 24 * time.Hour, false},
		{"zero keeps forever", "0", 100 * 365 * 24 * time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, srv := newTestApp(t)
			put(t, srv, "/api/flags/f", `{"description":"x"}`)
			app.authz.Login(ctx, "nobody@x.io", "bad", "203.0.113.1", "ua") // failed login → login_events row
			if tc.setting != "" {
				if err := app.store.SetSetting(ctx, "audit_retention_days", json.RawMessage(tc.setting)); err != nil { t.Fatal(err) }
			}
			base := time.Now()
			app.now = func() time.Time { return base.Add(tc.shift) }
			if err := app.purgeAudit(ctx); err != nil { t.Fatal(err) }
			events := listEvents(t, srv, "limit=200")
			logins, _ := app.authz.LoginHistory(10, base.Add(tc.shift+time.Hour))
			if (len(events) > 0) != tc.wantEvents || (len(logins) > 0) != tc.wantEvents {
				t.Fatalf("events=%d logins=%d, wantKept=%v", len(events), len(logins), tc.wantEvents)
			}
		})
	}
}

func TestRetentionValidation(t *testing.T) {
	app, _ := newTestApp(t)
	for _, v := range []string{"-1", "1.5", `"30"`, "null", "36501", "true"} {
		if err := app.store.SetSetting(context.Background(), "audit_retention_days", json.RawMessage(v)); !errors.Is(err, ErrInvalid) { t.Fatalf("%s: err=%v, want ErrInvalid", v, err) }
	}
	for _, v := range []string{"0", "1", "365", "36500"} {
		if err := app.store.SetSetting(context.Background(), "audit_retention_days", json.RawMessage(v)); err != nil { t.Fatalf("%s: %v", v, err) }
	}
}

func TestPurgeRegisteredDaily(t *testing.T) // test helper reads app.sched.periodic under its mutex: entry "audit.purge" exists with interval 24h
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'TestPurge|TestRetention' ./...`
Expected: FAIL, `undefined: purgeAudit` / unknown setting key.

- [ ] **Step 3: Implement** `validRetention`, the `settingDefs` entry, `purgeAudit` (decode the setting into `int`; use M4's `at` encoding for the cutoff comparison on both tables) and the `Every` registration. Log the deleted row counts.

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add audit_retention.go audit_retention_test.go settings.go app.go
git commit -m "feat: audit retention setting with daily purge"
```

---

### Task 6: Timeline and JSON diff UI

**Files:**
- Create: `web/src/lib/diff.ts`, `web/src/lib/diff.test.ts`, `web/src/components/JsonDiff.svelte`, `web/src/components/Timeline.svelte`
- Modify: `web/src/api.ts`, `web/src/pages/AuditLog.svelte`, `web/src/pages/Flags.svelte` (flag detail), `web/package.json` (script `"test": "node --test src/lib/*.test.ts"`)

**Interfaces:**
- Consumes: `GET /api/events` (Task 4), `GET /api/events/export`; M4's `Event` fetch in `api.ts`; the existing authenticated fetch helper in `api.ts` (M2).
- Produces:
  - `api.ts`: `type AuditEvent = { id: number; at: string; actor_type: string; actor_id: string; actor_name: string; type: string; project: string; env: string; flag: string; data: unknown; before: unknown; ip: string; user_agent: string }`; `listEvents(filter: EventFilter): Promise<AuditEvent[]>` where `EventFilter = { flag?, env?, project?, actor?, from?, to?: string; cursor?: number; limit?: number }`; `downloadEvents(filter: Pick<EventFilter,'from'|'to'>): Promise<void>` (fetch through the authenticated helper, then save the blob as `bullship-audit.ndjson`).
  - `lib/diff.ts`: `type DiffRow = { path: string; kind: 'added'|'removed'|'changed'; before?: unknown; after?: unknown }`; `diffJSON(before: unknown, after: unknown): DiffRow[]`. Objects recurse by key in sorted order, arrays by index, paths are `a.b[2].c`. A key/index present on one side only is `added`/`removed` (a whole subtree is expanded to its leaves); equal leaves produce no row; a type change (object vs scalar vs array) is one `changed` row at that path; `null`/`undefined` on one side means every leaf of the other side is added/removed; rows omit `before`/`after` keys that do not apply.
  - `components/JsonDiff.svelte` props `{ before: unknown; after: unknown }`: renders the rows, `added` green, `removed` red, `changed` as old → new, and "No differences" when empty.
  - `components/Timeline.svelte` props `{ flag: string }`: newest-first list of `listEvents({flag, limit: 20})` with type, actor, env, relative time, IP; each row expands to `<JsonDiff>`; "Load more" uses the last id as `cursor` and disappears when a page is shorter than 20.

- [ ] **Step 1: Write the failing test** `web/src/lib/diff.test.ts` (imports `node:test`, `node:assert/strict`, `./diff.ts`):

```ts
test('changed leaf', () => assert.deepStrictEqual(
  diffJSON({ a: 1, b: { c: 2 } }, { a: 1, b: { c: 3 } }),
  [{ path: 'b.c', kind: 'changed', before: 2, after: 3 }]))
test('added and removed keys, sorted', () => assert.deepStrictEqual(
  diffJSON({ a: 1 }, { b: 2 }),
  [{ path: 'a', kind: 'removed', before: 1 }, { path: 'b', kind: 'added', after: 2 }]))
test('array growth', () => assert.deepStrictEqual(
  diffJSON({ r: [1, 2] }, { r: [1, 2, 3] }), [{ path: 'r[2]', kind: 'added', after: 3 }]))
test('null before expands to leaves', () => assert.deepStrictEqual(
  diffJSON(null, { a: { b: 1 } }), [{ path: 'a.b', kind: 'added', after: 1 }]))
test('null after removes leaves', () => assert.deepStrictEqual(
  diffJSON({ a: 1 }, null), [{ path: 'a', kind: 'removed', before: 1 }]))
test('equal values', () => assert.deepStrictEqual(diffJSON({ a: [1, { b: 2 }] }, { a: [1, { b: 2 }] }), []))
test('type change is one row', () => assert.deepStrictEqual(
  diffJSON({ a: { b: 1 } }, { a: 5 }), [{ path: 'a', kind: 'changed', before: { b: 1 }, after: 5 }]))
```

- [ ] **Step 2: Run to verify failure**

Run: `cd web && npm test`
Expected: FAIL, cannot find `./diff.ts`.

- [ ] **Step 3: Implement `diffJSON`** in `diff.ts` (no imports). If `npm run check` rejects the `.ts` extension in the test import, set `"allowImportingTsExtensions": true` in `web/tsconfig.app.json`.

- [ ] **Step 4: Run to verify pass**

Run: `cd web && npm test`
Expected: PASS (7 tests)

- [ ] **Step 5: Build the components and wiring.**
  - `api.ts`: the two functions above.
  - `Timeline.svelte` and `JsonDiff.svelte` as specified; add `<Timeline flag={flag.key} />` under a "History" heading in the flag detail view in `Flags.svelte`.
  - `AuditLog.svelte` (global feed): filter bar with Flag, Env, Project, Actor text inputs and From/To `datetime-local` inputs (converted with `new Date(v).toISOString()`), an "Apply" button, a "Load more" button using `cursor`, a row expand showing IP, user agent and `<JsonDiff>`, and an "Export NDJSON" button calling `downloadEvents` with the current From/To.

- [ ] **Step 6: Gates**

Run: `cd web && npm run check && npm run build && npm test`
Expected: PASS, no type errors.

- [ ] **Step 7: Browser smoke** against the real binary:
  1. `cd web && npm run build && cd .. && BULLSHIP_TRUSTED_PROXIES=127.0.0.0/8 go run .`; open the UI and sign in as M2/B4 requires.
  2. Flags → create `smoke-flag`, toggle it on in production, edit its description. Open `smoke-flag`: History lists `flag.created`, `state.updated`, `flag.updated`, newest first; expanding `flag.updated` shows the old description in red and the new in green; expanding `flag.created` shows only green rows.
  3. In a terminal: `curl -s -X PUT localhost:8080/api/flags/smoke-flag -H 'Authorization: Bearer <admin token>' -H 'X-Forwarded-For: 198.51.100.7' -H 'content-type: application/json' -d '{"description":"via curl"}'`; Refresh History: the new row's IP is `198.51.100.7`.
  4. Audit log page: filter Flag = `smoke-flag` leaves only that flag's rows; Actor = `nobody` leaves none; "Load more" appears only with more than one page; "Export NDJSON" downloads `bullship-audit.ndjson` whose lines are JSON events, oldest first.

- [ ] **Step 8: Commit**

```bash
git add web/src web/package.json web/tsconfig.app.json
git commit -m "feat(ui): flag timeline with JSON diff and audit filters"
```

---

### Task 7: Docs and spec status

**Files:**
- Modify: `docs/arc42.md`, `docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md` (heading of §6 B6)

**Interfaces:**
- Consumes: everything above.
- Produces: documentation only.

- [ ] **Step 1: Update `docs/arc42.md`** in the same change:
  - §5 building blocks: `scheduler.go` (durable `jobs` table, one goroutine, periodic `Every`), `audit_meta.go`, `audit_export.go`, `audit_retention.go`; new env var `BULLSHIP_TRUSTED_PROXIES` in §7.
  - §6 runtime: scheduler loop (tick → periodic tasks → due jobs, one tx per job, wake on `Schedule`, 1-minute idle cap); event write path with `Before`/IP/UA; export batching.
  - §8 crosscutting: client IP rule (rightmost untrusted `X-Forwarded-For` hop behind a trusted peer); "`Before` is mandatory for update/delete/revoke events" enforced in `recordEvent`; retention setting `audit_retention_days` (default 365, 0 = forever; also purges login history).
  - §9 ADR rows: single durable scheduler instead of per-feature timers; export in keyset batches because of the single DB connection.
  - §11: `ponytail` ceilings (scheduler runs periodic tasks and jobs on one goroutine; retention purge is one transaction).
  - §12 glossary: *Scheduler job*, *Trusted proxy*, *Audit retention*.
- [ ] **Step 2: Flip the spec status:** in the spec, change the heading `### B6: Advanced audit log and event timeline (extends M4)` to end with ` *(implemented)*`.
- [ ] **Step 3: Run gates**

Run: `go vet ./... && go test -race ./... && cd web && npm run check && npm run build`
Expected: PASS

- [ ] **Step 4: Commit**

```bash
git add docs/arc42.md docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md
git commit -m "docs: arc42 and spec status for B6"
```

---

## Contract deviations

Additive clarifications to the index's "B6: produces", none renames or re-signs anything:

- `App` also gains `now func() time.Time` (default `time.Now`); the scheduler and `purgeAudit` use it. Later plans that need time-travel in tests should use it too.
- `Scheduler.Every` semantics: first run happens at `Start`, then every `interval`.
- `recordEvent` returns an error when `Event.Before == nil` for a type ending in `.updated`, `.deleted` or `.revoked`; sites with no prior object pass `json.RawMessage("null")`. Every later plan (B7 `cr.*` updates, B9, B10, ...) that records such events must set `Before`.
- `Cancel` returns `ErrNotFound` (unknown id) / `ErrConflict` (job not pending).
- Job handlers must use only the supplied `tx` (single DB connection); B7, B8 and B10 handlers are subject to this.
- `jobs.due_at` is stored as unix milliseconds (INTEGER).
