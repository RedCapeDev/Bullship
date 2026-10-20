# B8 Analytics and Network View Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Operators see how often each flag is evaluated (per env and reason, as sparklines and a range query), which SDK clients are connected, and which flags are stale. Unleash only offers this in Enterprise.

**Architecture:** `insights.go` owns a lock-free `Counters` (a `sync.Map` of `*atomic.Int64`). Server-side evaluate handlers and `POST /api/metrics` (fed by the Go SDK, which evaluates locally) increment it. A `Scheduler.Every` tick drains it into an hourly SQLite table in one transaction. An hourly tick rolls raw hours older than 30 days into a daily table and purges. A mutex-guarded in-memory `ClientTracker` records connected clients. Stale flags are computed from the count tables plus a new `flags.created_at` column.

**Tech Stack:** Go stdlib (`sync`, `sync/atomic`, `database/sql`), `modernc.org/sqlite` (existing), Svelte 5 + TypeScript, plain `testing`.

**Spec:** [docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md](../specs/2026-10-20-beyond-unleash-oss-design.md) §6 B8. Contract: [milestones index](2026-10-20-milestones-index.md) "B8: produces".

**Precondition:** Every earlier row of the index has merged (M1, B1, B2, M2, B3, B4, B5, M3, M4, B6, B7). In particular this plan uses `Scheduler.Every`, `settingDefs`, `Auth.CreateKey`/`Require`, `Authz.CanSeeProject`, `Store.Config`, `eval.Config.Evaluate`, and the append-only `migrations` slice.

## Global Constraints

- No new Go or npm dependencies.
- Evaluation read path: no Store lock beyond what M2 already takes, no SQLite I/O, no allocation on an existing counter key. `Counters.Inc` touches nothing but its own map.
- Flush every 60 s, swap-and-drain, one transaction, never under the Store lock. A crash loses at most 60 s of counts. A failed flush re-adds the drained counts.
- Retention: raw hours 30 days, daily rollups 400 days.
- Instance ids capped at 1000 per client (`ponytail:`). Clients are in memory only.
- `stale_after_days` setting, default 30, valid range 1..400.
- Schema change is **one appended element** of `migrations`; existing elements are never edited.
- Errors are plain text via `http.Error` / `reply`; status from sentinel errors only.
- Gates per task: `go vet ./... && go test -race ./...`; UI tasks add `cd web && npm run check && npm run build`; Go SDK task also runs `go test -race ./sdk/go/...` (covered by `./...`).

## Review Focus

1. A flush racing with increments must neither lose nor double count, and a failed DB write must not drop counts. Task 1 `TestCountersConcurrentSwapLosesNothing`; Task 2 `TestFlushFailureKeepsCounts`.
2. A hostile or buggy `POST /api/metrics` (huge bucket list, negative or zero count, junk reason, unknown flag) must not grow memory without bound or corrupt counts. Task 3.
3. Spoofed `X-Bullship-App`, `User-Agent`, `X-Bullship-Instance` headers must not grow the tracker without bound. Task 3.
4. A flag created a minute ago that was never evaluated must not show up as stale; deleted flags must not show up at all. Task 4 `TestStaleFlags`.
5. A range query spanning the raw/daily boundary must not double count rolled-up hours. Task 2 `TestRollupMovesOldHoursToDaily`; Task 4 `TestFlagInsightsDaily`.

---

### Task 1: Lock-free `Counters`

**Files:**
- Create: `insights.go`
- Test: `insights_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces (exactly the index contract):
  - `type counterKey struct{ Env, Flag, Reason string }`
  - `type Counters struct{ m sync.Map }`: the zero value is ready to use.
  - `func (c *Counters) Inc(env, flag, reason string, n int64)`: `n <= 0` is ignored.
  - `func (c *Counters) Swap() map[counterKey]int64`: returns every non-zero count and resets it to zero atomically, per key.

- [ ] **Step 1: Write the failing tests** in `insights_test.go`

```go
func TestCountersIncSwap(t *testing.T) {
	var c Counters
	c.Inc("production", "f", "default", 2)
	c.Inc("production", "f", "default", 3)
	c.Inc("staging", "f", "rule:0", 1)
	c.Inc("staging", "f", "rule:0", 0)
	c.Inc("staging", "f", "rule:0", -4)
	want := map[counterKey]int64{{"production", "f", "default"}: 5, {"staging", "f", "rule:0"}: 1}
	if got := c.Swap(); !reflect.DeepEqual(got, want) { t.Fatalf("Swap = %v, want %v", got, want) }
	if got := c.Swap(); len(got) != 0 { t.Fatalf("second Swap = %v, want empty", got) }
}

func TestCountersConcurrentSwapLosesNothing(t *testing.T) {
	c := &Counters{}
	const workers, per = 8, 10000
	var wg sync.WaitGroup
	stop := make(chan struct{})
	total := map[counterKey]int64{}
	done := make(chan struct{})
	go func() { // flusher
		defer close(done)
		for {
			for k, v := range c.Swap() { total[k] += v }
			select { case <-stop: return; default: }
		}
	}()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < per; i++ { c.Inc("production", fmt.Sprintf("f%d", i%3), "default", 1) }
		}(w)
	}
	wg.Wait(); close(stop); <-done
	for k, v := range c.Swap() { total[k] += v }
	var sum int64
	for _, v := range total { sum += v }
	if sum != workers*per { t.Fatalf("counted %d, want %d", sum, workers*per) }
}

func TestCountersIncExistingKeyDoesNotAllocate(t *testing.T) {
	var c Counters
	c.Inc("production", "f", "default", 1)
	if n := testing.AllocsPerRun(100, func() { c.Inc("production", "f", "default", 1) }); n != 0 {
		t.Fatalf("allocs = %v, want 0", n)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -run TestCounters ./...`
Expected: FAIL, `undefined: Counters`

- [ ] **Step 3: Implement `counterKey`, `Counters`, `Inc`, `Swap` in `insights.go`**

`Inc`: `Load` the key first and only `LoadOrStore(k, new(atomic.Int64))` on a miss (keeps the hot path allocation-free), then `Add(n)`. `Swap`: `Range`, `v.Swap(0)`, keep non-zero. Entries are never deleted (deleting would race with a concurrent `Inc` that already holds the pointer and lose its count). Comment: `// ponytail: entries live until restart; cardinality is bounded by envs × flags × reasons.`

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race -run TestCounters ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add insights.go insights_test.go
git commit -m "feat(insights): lock-free evaluation counters"
```

---

### Task 2: Persistence, flush, rollup, evaluate instrumentation

**Files:**
- Modify: `insights.go`, `migrate.go` (append one element to `migrations`), `app.go` (`App` fields, `newApp`, `Close`), `store.go` (`PutFlag` INSERT gains `created_at`), the two evaluate handlers (`POST /api/environments/{env}/evaluate` and `/evaluate/{key}`; locate with grep `evaluate` in `api_flags.go`/`api_envs.go`)
- Test: `insights_test.go`

**Interfaces:**
- Consumes: `Counters` (Task 1); `Scheduler.Every`; `Store.Config(env, projects) (*eval.Config, bool)`; `eval.Config.Evaluate(key, ctx) (json.RawMessage, string, bool)`; `Principal.Projects`.
- Produces:
  - Schema (migration func `migrateInsights(tx *sql.Tx) error`, appended last in `migrations`):
    - `eval_counts(hour INTEGER, env TEXT, flag TEXT, reason TEXT, count INTEGER, PRIMARY KEY(hour, env, flag, reason)) WITHOUT ROWID` plus `CREATE INDEX eval_counts_flag ON eval_counts(flag, hour)`. `hour` = Unix seconds truncated to the hour, UTC.
    - `eval_counts_daily(day INTEGER, env TEXT, flag TEXT, reason TEXT, count INTEGER, PRIMARY KEY(day, env, flag, reason)) WITHOUT ROWID` plus `CREATE INDEX eval_counts_daily_flag ON eval_counts_daily(flag, day)`. `day` = Unix seconds truncated to the UTC day.
    - `ALTER TABLE flags ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0`, then `UPDATE flags SET created_at = <Unix now>` so existing flags are not instantly stale.
  - `App.counters *Counters`, `App.clients *ClientTracker` (the tracker is Task 3; here only `counters` is added), initialised in `newApp`.
  - `const rawRetention = 30 * 24 * time.Hour`, `const dailyRetention = 400 * 24 * time.Hour`
  - `var insightsFlushEvery = time.Minute`, `var insightsRollupEvery = time.Hour`
  - `func flushCounts(ctx context.Context, db *sql.DB, c *Counters, now time.Time) error`: `Swap`, then one tx of `INSERT … ON CONFLICT(hour,env,flag,reason) DO UPDATE SET count = count + excluded.count`. On any error it re-adds every drained count with `Inc` and returns the error.
  - `func rollupCounts(ctx context.Context, db *sql.DB, now time.Time) error`: in one tx, add raw rows with `hour < now - rawRetention` into `eval_counts_daily` (same upsert-add, grouped by day), delete them from `eval_counts`, delete `eval_counts_daily` rows with `day < now - dailyRetention`.
  - `func (a *App) flushInsights(ctx context.Context, now time.Time) error`: `flushCounts(ctx, a.db, a.counters, now)`.
  - `func evaluateAllCounted(c *Counters, env string, cfg *eval.Config, ctx map[string]any) map[string]json.RawMessage`: evaluates every flag in `cfg.Flags` with `cfg.Evaluate`, calls `c.Inc(env, key, reason, 1)`, returns the key→value map (same shape `cfg.EvaluateAll` returns).
  - `newApp` registers `a.sched.Every("insights.flush", insightsFlushEvery, …flushInsights(ctx, a.now()))` and `a.sched.Every("insights.rollup", insightsRollupEvery, …rollupCounts(ctx, a.db, a.now()))`. `Every` runs first at `Start` (harmless: counters are empty then), then every interval; these callbacks receive only `ctx` and use `a.db` (they are not `Handle` job handlers, so the "only the received `*sql.Tx`" rule does not apply). `Close` flushes counters once, before closing the DB. All time-dependent logic in this plan uses `a.now` (B6), never `time.Now` directly, so tests can fake the clock.
  - Handlers: evaluate-all uses `Store.Config(env, principal.Projects)` then `evaluateAllCounted`; evaluate-one calls `a.counters.Inc(env, key, reason, 1)` when the flag exists. The response bodies are unchanged. Stream and config routes are not counted (config is evaluated by the SDK, which reports via `POST /api/metrics`; `// ponytail: stream snapshots are not counted`).

- [ ] **Step 1: Write the failing tests** in `insights_test.go`. Add helper `countRows(t, a *App, table string) map[string]int64` returning `"<env>/<flag>/<reason>" → SUM(count)` from `eval_counts` (or `eval_counts_daily`).

```go
func TestEvaluateCountsAndFlush(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":false,"rules":[{"conditions":[{"attr":"country","op":"eq","value":"PL"}],"value":true}]}`)
	do(t, srv, "POST", "/api/environments/production/evaluate/f", `{"country":"PL"}`)
	do(t, srv, "POST", "/api/environments/production/evaluate/f", `{"country":"DE"}`)
	do(t, srv, "POST", "/api/environments/production/evaluate", `{"country":"PL"}`)
	if err := a.flushInsights(context.Background(), time.Now()); err != nil { t.Fatal(err) }
	want := map[string]int64{"production/f/rule:0": 2, "production/f/default": 1}
	if got := countRows(t, a, "eval_counts"); !reflect.DeepEqual(got, want) { t.Fatalf("rows = %v, want %v", got, want) }
	a.flushInsights(context.Background(), time.Now()) // nothing new: totals unchanged
	if got := countRows(t, a, "eval_counts"); !reflect.DeepEqual(got, want) { t.Fatalf("after 2nd flush = %v", got) }
}

func TestFlushUpsertAdds(t *testing.T) {
	a, _ := newTestApp(t)
	now := time.Now()
	a.counters.Inc("production", "f", "default", 4)
	a.flushInsights(context.Background(), now)
	a.counters.Inc("production", "f", "default", 6)
	a.flushInsights(context.Background(), now)
	if got := countRows(t, a, "eval_counts")["production/f/default"]; got != 10 { t.Fatalf("count = %d, want 10", got) }
}

func TestFlushFailureKeepsCounts(t *testing.T) {
	a, _ := newTestApp(t)
	a.counters.Inc("production", "f", "default", 7)
	cctx, cancel := context.WithCancel(context.Background()); cancel()
	if err := flushCounts(cctx, a.db, a.counters, time.Now()); err == nil { t.Fatal("want error on cancelled ctx") }
	if got := a.counters.Swap()[counterKey{"production", "f", "default"}]; got != 7 { t.Fatalf("kept %d, want 7", got) }
}

func TestCloseFlushes(t *testing.T) { // newApp with temp DB; Inc 3; a.Close(); reopen DB via openDB(path) → SUM(count) == 3
}

func TestRollupMovesOldHoursToDaily(t *testing.T) {
	a, _ := newTestApp(t)
	now := time.Now().UTC().Truncate(time.Hour)
	old := now.Add(-31 * 24 * time.Hour).Truncate(24 * time.Hour)
	seedRaw(t, a, old, "production", "f", "default", 2)                  // helper: INSERT INTO eval_counts
	seedRaw(t, a, old.Add(5*time.Hour), "production", "f", "default", 3) // same day
	seedRaw(t, a, now.Add(-24*time.Hour), "production", "f", "default", 9)
	seedDaily(t, a, now.Add(-401*24*time.Hour).Truncate(24*time.Hour), "production", "f", "default", 1) // helper: INSERT INTO eval_counts_daily
	for i := 0; i < 2; i++ { // idempotent
		if err := rollupCounts(context.Background(), a.db, now); err != nil { t.Fatal(err) }
		if got := countRows(t, a, "eval_counts")["production/f/default"]; got != 9 { t.Fatalf("raw = %d, want 9", got) }
		if got := countRows(t, a, "eval_counts_daily")["production/f/default"]; got != 5 { t.Fatalf("daily = %d, want 5 (old rows rolled up, 401d row purged)", got) }
	}
}

func TestFlagsHaveCreatedAt(t *testing.T) { // PUT /api/flags/f; SELECT created_at FROM flags WHERE key='f' is within 5 s of time.Now().Unix()
}

func TestInsightsJobsRun(t *testing.T) {
	// set insightsFlushEvery = 50*time.Millisecond (restore with t.Cleanup) BEFORE newTestApp.
	// If newTestApp does not already start the scheduler, call a.sched.Start(ctx) with a ctx cancelled in t.Cleanup.
	// a.counters.Inc("production","f","default",1); poll countRows(eval_counts) every 20 ms for up to 2 s until it holds 1.
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'TestEvaluateCounts|TestFlush|TestCloseFlushes|TestRollup|TestFlagsHaveCreatedAt|TestInsightsJobsRun' ./...`
Expected: FAIL, `undefined: flushCounts` / `a.counters`

- [ ] **Step 3: Implement** everything under Produces. In `store.go`, add `created_at` (Unix now) to the `PutFlag` INSERT column list only; the `ON CONFLICT … DO UPDATE` clause must not touch it.

- [ ] **Step 4: Run the whole suite** (all earlier tests must still pass)

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Add `BenchmarkEvaluateWithCounters` and its lock test** in `insights_test.go`. `newBenchApp(b *testing.B) *App` calls `newApp(Config{DBPath: filepath.Join(b.TempDir(), "b.db"), AdminToken: testAdminToken})` and `b.Cleanup`s `Close`. The test and the benchmark both create flag `f` (enabled, default `true`, one rule) via `a.store.PutFlag`/`PutState`, fetch `cfg, _ := a.store.Config("production", nil)`, then **hold the Store's write lock** (the M1 `sync.RWMutex` field; use its real name, `mu` in M1) while evaluating:

```go
func TestEvaluateCountedTakesNoStoreLock(t *testing.T) {
	// a, cfg as above
	a.store.mu.Lock(); defer a.store.mu.Unlock()
	done := make(chan map[string]json.RawMessage)
	go func() { done <- evaluateAllCounted(a.counters, "production", cfg, map[string]any{"country": "PL"}) }()
	select {
	case got := <-done:
		if string(got["f"]) != "true" { t.Fatalf("got %s", got["f"]) }
	case <-time.After(2 * time.Second):
		t.Fatal("evaluateAllCounted blocked on the Store lock")
	}
	if n := a.counters.Swap()[counterKey{"production", "f", "rule:0"}]; n != 1 { t.Fatalf("counted %d, want 1", n) }
}

func BenchmarkEvaluateWithCounters(b *testing.B) {
	// a, cfg as above; a.store.mu.Lock() held for the whole benchmark; a flusher goroutine calls a.counters.Swap() every ms.
	// watchdog := time.AfterFunc(30*time.Second, func() { panic("evaluation path blocked on Store lock") }); defer watchdog.Stop()
	// b.ReportAllocs(); b.RunParallel(func(pb *testing.PB) { for pb.Next() { evaluateAllCounted(a.counters, "production", cfg, ctx) } })
}
```

Run: `go test -race -run TestEvaluateCountedTakesNoStoreLock ./... && go test -run xxx -bench BenchmarkEvaluateWithCounters -benchtime 20000x ./...`
Expected: PASS; the benchmark completes (a hang means a lock is on the path).

- [ ] **Step 6: Commit**

```bash
git add insights.go insights_test.go migrate.go app.go store.go api_flags.go api_envs.go
git commit -m "feat(insights): persist evaluation counts hourly with daily rollup"
```

---

### Task 3: Client tracker and `POST /api/metrics`

**Files:**
- Modify: `insights.go`, `app.go` (`App.clients`, route registration in `Handler`, `flushInsights` prunes)
- Test: `insights_test.go`

**Interfaces:**
- Consumes: `Counters` (Task 1); `Principal`, `principalFrom`, `KeyServer`, `KeyClient`, `Auth.Require`, `Auth.CreateKey`, `decode`, `validKey`; `Store.Config`.
- Produces:
  - `type ClientInfo struct { KeyID string `json:"key_id"`; App string `json:"app"`; SDK string `json:"sdk"`; LastSeen time.Time `json:"last_seen"`; RequestsLastHour int64 `json:"requests_last_hour"`; Instances int `json:"instances"` }`
  - `type ClientTracker struct{ /* mutex + map */ }`
  - `func newClientTracker(now func() time.Time) *ClientTracker`
  - `func (t *ClientTracker) Seen(keyID, app, sdk, instance string)`: one request. `app`/`sdk` are truncated to 64 bytes. At most 1000 distinct non-empty instance ids per client (`// ponytail: past 1000 distinct instances the count saturates`); at most 10000 clients in total (new ones beyond that are dropped, `// ponytail`).
  - `func (t *ClientTracker) List() []ClientInfo`: sorted by `LastSeen` descending; `Instances = len(ids)`; `RequestsLastHour` = requests recorded in the last 60 minutes (minute buckets).
  - `func (t *ClientTracker) Prune()`: drops clients not seen for 24 h; `flushInsights` calls it.
  - `func (a *App) trackClient(next http.Handler) http.Handler`: if `principalFrom` yields `Kind=="apikey"` with `KeyType` server or client, call `a.clients.Seen(p.ID, r.Header.Get("X-Bullship-App"), r.UserAgent(), r.Header.Get("X-Bullship-Instance"))`. It is wrapped inside `auth.Require(...)` for the routes evaluate, evaluate/{key}, config, config/stream, stream, and metrics.
  - `func (a *App) metricsHandler() http.HandlerFunc` for `POST /api/metrics`, `auth.Require(KeyServer)`. Body `{"buckets":[{"flag":"f","reason":"rule:0","count":12}]}`. Env comes from the principal. Responds 204. Rules: more than 1000 buckets, `count <= 0` or `count > 1_000_000_000`, a flag that is not `validKey`, or a reason not matching `^[a-z0-9_:.-]{1,96}$` give 400 and nothing is counted. A flag that does not exist in the key's `Store.Config(env, p.Projects)` is skipped silently.

- [ ] **Step 1: Write the failing tests** in `insights_test.go`

```go
func TestClientTrackerCountsAndCaps(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	tr := newClientTracker(func() time.Time { return now })
	for i := 0; i < 1500; i++ { tr.Seen("k1", "shop", "bullship-go/0.1.0", fmt.Sprintf("i%d", i)) }
	tr.Seen("k1", "shop", "bullship-go/0.1.0", "") // empty instance never counts
	tr.Seen("k2", "", "curl/8", "")
	l := tr.List()
	if len(l) != 2 { t.Fatalf("clients = %d, want 2", len(l)) }
	var k1 ClientInfo
	for _, c := range l { if c.KeyID == "k1" { k1 = c } }
	if k1.Instances != 1000 || k1.RequestsLastHour != 1501 || k1.App != "shop" { t.Fatalf("k1 = %+v", k1) }
	now = now.Add(61 * time.Minute)
	if got := tr.List()[0].RequestsLastHour; got != 0 { t.Fatalf("after 61m = %d, want 0", got) }
}

func TestClientTrackerTruncatesAndBoundsClients(t *testing.T) {
	tr := newClientTracker(time.Now)
	tr.Seen("k", strings.Repeat("a", 500), strings.Repeat("b", 500), "")
	if c := tr.List()[0]; len(c.App) != 64 || len(c.SDK) != 64 { t.Fatalf("not truncated: %d/%d", len(c.App), len(c.SDK)) }
	for i := 0; i < 10500; i++ { tr.Seen("k", fmt.Sprintf("app%d", i), "sdk", "") }
	if n := len(tr.List()); n > 10000 { t.Fatalf("clients = %d, want <= 10000", n) }
}

func TestClientTrackerPrune(t *testing.T) // Seen; advance injected clock 25 h; Prune; List() is empty

func TestTrackClientMiddleware(t *testing.T) {
	a, srv := newTestApp(t)
	_, tok, _ := a.auth.CreateKey(context.Background(), "sdk", KeyServer, "production", nil)
	req, _ := http.NewRequest("GET", srv.URL+"/api/environments/production/config", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("X-Bullship-App", "shop"); req.Header.Set("X-Bullship-Instance", "pod-1")
	resp, _ := http.DefaultClient.Do(req); resp.Body.Close()
	l := a.clients.List()
	if len(l) != 1 || l[0].App != "shop" || l[0].Instances != 1 { t.Fatalf("clients = %+v", l) }
	do(t, srv, "GET", "/api/flags", "") // admin traffic is not a connected client
	if n := len(a.clients.List()); n != 1 { t.Fatalf("admin request tracked: %d clients", n) }
}

func TestMetricsEndpoint(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	_, tok, _ := a.auth.CreateKey(context.Background(), "sdk", KeyServer, "production", nil)
	post := func(body string) int { code, _ := doAs(t, srv, tok, "POST", "/api/metrics", body); return code }
	if c := post(`{"buckets":[{"flag":"f","reason":"rule:0","count":12},{"flag":"f","reason":"default","count":3},{"flag":"ghost","reason":"default","count":5}]}`); c != 204 { t.Fatalf("status %d", c) }
	got := a.counters.Swap()
	want := map[counterKey]int64{{"production", "f", "rule:0"}: 12, {"production", "f", "default"}: 3}
	if !reflect.DeepEqual(got, want) { t.Fatalf("counted %v, want %v", got, want) }
}

func TestMetricsRejectsHostileInput(t *testing.T) {
	// table over bodies, each → 400 and a.counters.Swap() stays empty (also for the valid bucket sent in the same body):
	//  count 0; count -1; count 1000000001; reason "Rule 0"; reason of 97 chars; flag "BAD KEY";
	//  1001 buckets; `{"buckets":[{"flag":"f","reason":"default","count":1},{"flag":"f","reason":"x y","count":1}]}`; body "not json".
	// A client key and no key → 403 / 401. An admin token → 403 (metrics is server-key only).
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'TestClientTracker|TestTrackClient|TestMetrics' ./...`
Expected: FAIL, `undefined: newClientTracker`

- [ ] **Step 3: Implement** the Produces block in `insights.go`; wire `App.clients = newClientTracker(a.now)`, the middleware and the metrics route in `app.go`.

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add insights.go insights_test.go app.go
git commit -m "feat(insights): connected client tracker and POST /api/metrics"
```

---

### Task 4: Insight queries, stale flags, setting

**Files:**
- Modify: `insights.go`, `app.go` (routes)
- Test: `insights_test.go`

**Interfaces:**
- Consumes: tables from Task 2, `ClientTracker.List` (Task 3), `settingDefs`/`Store.Setting`, `Authz.CanSeeProject(p Principal, project string) bool`, `principalFrom`, `Store.List("")`.
- Produces:
  - `settingDefs["stale_after_days"] = settingDef{Default: 30, Validate: <JSON integer 1..400>}`, registered in an `init()` in `insights.go`.
  - ```go
    type Point struct { T time.Time `json:"t"`; Count int64 `json:"count"` }
    type FlagInsights struct {
        Flag        string           `json:"flag"`
        From, To    time.Time        // json: "from", "to"
        Granularity string           `json:"granularity"` // "hour" | "day"
        Total       int64            `json:"total"`
        Series      []Point          `json:"series"`
        Envs        map[string]int64 `json:"envs"`
        Reasons     map[string]int64 `json:"reasons"`
    }
    type StaleFlag struct { Flag, Project, Kind string; LastEvaluated *time.Time; Value json.RawMessage } // Kind "unused"|"constant"; json: snake_case, value omitempty
    ```
  - `func (a *App) flagInsights(flag string, from, to, now time.Time) (FlagInsights, error)`: the handler passes `a.now()`. Granularity is `hour` only when `to-from <= 7d` and `from >= now-rawRetention`, else `day`. Buckets run from `from.Truncate(g)` to `to.Truncate(g)` inclusive, zero-filled, UTC. `day` series merge `eval_counts` (grouped by UTC day) with `eval_counts_daily`; there is no double count because rollup deletes the raw rows in the same tx. Unflushed in-memory counts are not included (≤ 60 s lag).
  - `func (a *App) sparklines(days int, now time.Time) (map[string][]int64, error)`: per flag, `days` UTC-day totals, oldest first, ending with today's day. Flags with no data are absent.
  - `func (a *App) staleFlags(now time.Time) ([]StaleFlag, error)`, with `stale_after_days = N` and `cutoff = now - N days`. A flag that exists in `flags` is reported only when `created_at <= cutoff`:
    - `unused`: its latest evaluation (max of raw `hour` and daily `day` over all envs) is before `cutoff`, or it has none. `LastEvaluated` is nil when it has none.
    - `constant`: not unused, **and** every count row since `cutoff` has reason `default` or `disabled`, **and** the `default` JSON of every environment is equal (missing state counts as `false`). `Value` is that default. `// ponytail: a default changed inside the window is not detected.`
    - Sorted by `Flag`. Never `nil` (empty slice).
  - Routes (admin management reads, registered like `GET /api/events`):
    - `GET /api/insights/flags/{key}?from=&to=`: RFC 3339; defaults `to=now`, `from=to-24h`; 400 on parse error, `from > to`, or range over 400 days; 404 when the flag does not exist or `CanSeeProject` is false.
    - `GET /api/insights/sparklines?days=7` (additive to the contract; `days` 1..30 else 400).
    - `GET /api/insights/clients` → `[]ClientInfo`, never `null`.
    - `GET /api/insights/stale` → `[]StaleFlag`, filtered by `CanSeeProject`.

- [ ] **Step 1: Write the failing tests** in `insights_test.go`. Helpers: `seedRaw` and `seedDaily` (Task 2), `setCreated(t, a, flag string, at time.Time)` (`UPDATE flags SET created_at=?`).

```go
func TestFlagInsightsHourly(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	now := time.Now().UTC().Truncate(time.Hour)
	seedRaw(t, a, now.Add(-1*time.Hour), "production", "f", "default", 5)
	seedRaw(t, a, now.Add(-1*time.Hour), "staging", "f", "rule:0", 2)
	seedRaw(t, a, now.Add(-3*time.Hour), "production", "f", "default", 4)
	q := fmt.Sprintf("?from=%s&to=%s", now.Add(-6*time.Hour).Format(time.RFC3339), now.Format(time.RFC3339))
	code, body := do(t, srv, "GET", "/api/insights/flags/f"+q, "")
	var got FlagInsights
	json.Unmarshal([]byte(body), &got)
	if code != 200 || got.Granularity != "hour" || got.Total != 11 || len(got.Series) != 7 { t.Fatalf("%d %+v", code, got) }
	if got.Series[5].Count != 7 || got.Series[3].Count != 4 || got.Series[6].Count != 0 { t.Fatalf("series %+v", got.Series) }
	if !reflect.DeepEqual(got.Envs, map[string]int64{"production": 9, "staging": 2}) { t.Fatalf("envs %v", got.Envs) }
	if !reflect.DeepEqual(got.Reasons, map[string]int64{"default": 9, "rule:0": 2}) { t.Fatalf("reasons %v", got.Reasons) }
}

func TestFlagInsightsDaily(t *testing.T) {
	// seedDaily at day(now-35d) "production" "f" "default" 10; seedRaw at hour(now-2d) 3. Query from=now-40d to=now.
	// → granularity "day", total 13, len(series) == 41, the point at day(now-35d) has count 10.
}

func TestFlagInsightsErrors(t *testing.T) {
	// unknown flag → 404; from after to → 400; from=garbage → 400; range of 401 days → 400;
	// no params on an existing flag with no data → 200, total 0, series is a non-nil list (JSON `"series":[` not `null`), envs/reasons `{}`.
}

func TestSparklines(t *testing.T) {
	// seedRaw at start-of-today(UTC) → 3 and start-of-today-48h → 4 for "f"; GET /api/insights/sparklines?days=3 → {"f":[4,0,3]}.
	// days=0 and days=31 → 400. Empty DB → `{}`.
}

func TestClientsEndpoint(t *testing.T) {
	// a.clients.Seen("k1","shop","bullship-go/0.1.0","pod-1"); GET /api/insights/clients → one element with key_id "k1", app "shop", instances 1.
	// Empty tracker → body `[]`.
}

func TestStaleFlags(t *testing.T) {
	a, srv := newTestApp(t)
	now := time.Now().UTC().Truncate(time.Hour)
	long := now.Add(-40 * 24 * time.Hour)
	for _, k := range []string{"never", "busy", "fresh", "const", "old", "gone"} { put(t, srv, "/api/flags/"+k, `{"description":"x"}`) }
	put(t, srv, "/api/environments/production/flags/const", `{"enabled":true,"default":true}`)
	for _, k := range []string{"never", "busy", "const", "old", "gone"} { setCreated(t, a, k, long) }
	seedRaw(t, a, now.Add(-5*24*time.Hour), "production", "busy", "rule:0", 3)
	seedRaw(t, a, now.Add(-2*24*time.Hour), "production", "const", "default", 8)
	seedDaily(t, a, now.Add(-45*24*time.Hour).Truncate(24*time.Hour), "production", "old", "default", 1)
	seedRaw(t, a, now.Add(-1*time.Hour), "production", "gone", "default", 1)
	do(t, srv, "DELETE", "/api/flags/gone", "")
	kinds := func() map[string]string { // GET /api/insights/stale → flag → kind
	}
	want := map[string]string{"never": "unused", "old": "unused", "const": "constant"}
	// fresh: created now → absent. busy: rule reason → absent. gone: deleted → absent.
	if got := kinds(); !reflect.DeepEqual(got, want) { t.Fatalf("stale = %v, want %v", got, want) }
	// the "never" entry has no last_evaluated; the "const" entry has value `true`.
	a.store.SetSetting(context.Background(), "stale_after_days", json.RawMessage(`3`))
	if got := kinds(); got["busy"] != "unused" { t.Fatalf("busy not stale at 3 days: %v", got) }
}

func TestStaleAfterDaysSetting(t *testing.T) {
	// Validate rejects `0`, `401`, `"x"`, `1.5` and accepts `1`, `400`; unset value reads back 30 (Store.Setting).
}

func TestInsightsRespectProjectVisibility(t *testing.T) {
	// private project "secret" (B5) holding flag "s": a viewer user not assigned to it gets 404 on GET /api/insights/flags/s
	// and does not see "s" in /api/insights/stale. Use the B5 helpers/ routes the B5 tests use to create the user and the private project.
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -run 'TestFlagInsights|TestSparklines|TestClientsEndpoint|TestStale|TestInsightsRespect' ./...`
Expected: FAIL (404 from the UI file server / `undefined: FlagInsights`)

- [ ] **Step 3: Implement** the Produces block. Read queries run on `a.db` (admin reads, never the evaluate path). Register the four routes in `Handler`.

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add insights.go insights_test.go app.go
git commit -m "feat(insights): flag insights, sparklines, clients and stale flags API"
```

---

### Task 5: Go SDK metrics flush

**Files:**
- Create: `sdk/go/metrics.go`
- Modify: `sdk/go/` client file (`Options`, `New`, `Value`, `Close`; locate with grep `func New`)
- Test: `sdk/go/metrics_test.go`

**Interfaces:**
- Consumes: M2 `Options`, `New`, `Client.Value`, `Client.Close`; server `POST /api/metrics` (Task 3). The SDK tests reuse M2's fake-server helper if `sdk/go` has one; otherwise a `httptest` mux serving `GET /api/environments/production/config` with `{"version":1,"flags":{"f":{"key":"f","enabled":true,"default":true,"rules":[]}}}`, 404 for the stream path (the SDK falls back to polling), and a recording `POST /api/metrics`.
- Produces:
  - `Options` gains `App string` (sent as `X-Bullship-App`) and `MetricsInterval time.Duration` (default 60 s; negative disables reporting).
  - Every SDK request carries `User-Agent: bullship-go/<sdkVersion>` (`const sdkVersion = "0.1.0"`), `X-Bullship-App` when `App != ""`, and `X-Bullship-Instance: <16 random hex chars generated once in New>`. Implemented as `type headerTransport struct{ base http.RoundTripper; app, instance string }` wrapped around `Options.HTTPClient`'s transport, so it applies to every request regardless of where M2 builds them.
  - `type metrics struct{ mu sync.Mutex; m map[metricKey]int64 }`, `type metricKey struct{ flag, reason string }`, `func (m *metrics) add(flag, reason string)`, `func (m *metrics) drain() map[metricKey]int64`, `func (m *metrics) restore(d map[metricKey]int64)`.
  - `func (c *Client) flushMetrics(ctx context.Context) error`: drains, POSTs `{"buckets":[{"flag","reason","count"}…]}`, does nothing when empty (no request), calls `restore` on any transport error or non-2xx.
  - `Value` calls `metrics.add(key, reason)` exactly once per call whose `ok` is true (so `Bool` through `Value` counts once). Calls answered with `not_ready` are not counted.
  - A goroutine started in `New` flushes every `MetricsInterval`; `Close` stops it and does one final best-effort flush with a 5 s timeout.

- [ ] **Step 1: Write the failing tests** in `sdk/go/metrics_test.go`

```go
func TestMetricsFlushedWithHeaders(t *testing.T) {
	srv, rec := newMetricsServer(t) // rec.Bodies() []string, rec.Header(i) http.Header of the i-th POST
	c, err := New(ctx, Options{URL: srv.URL, Key: "bs_server_x", Env: "production", App: "shop", MetricsInterval: 20 * time.Millisecond})
	if err != nil { t.Fatal(err) }
	defer c.Close()
	<-c.Ready()
	for i := 0; i < 5; i++ { c.Bool("f", nil, false) }
	waitFor(t, 2*time.Second, func() bool { return rec.Total("f", "default") == 5 }) // sums counts of bucket {f, default} across POSTs
	h := rec.Header(0)
	if h.Get("X-Bullship-App") != "shop" || !strings.HasPrefix(h.Get("User-Agent"), "bullship-go/") || len(h.Get("X-Bullship-Instance")) != 16 { t.Fatalf("headers %v", h) }
	if h.Get("Authorization") != "Bearer bs_server_x" { t.Fatalf("auth %q", h.Get("Authorization")) }
}

func TestMetricsRetryKeepsCountsExactlyOnce(t *testing.T) {
	// server answers the first POST /api/metrics with 500, then 204. 3 Bool calls. Eventually rec.Total("f","default") == 3 (not 0, not 6).
}

func TestMetricsNoRequestWhenIdle(t *testing.T) // 100 ms with interval 10 ms and zero evaluations → rec.Count() == 0

func TestMetricsDisabled(t *testing.T) // MetricsInterval: -1, 3 Bool calls, Close → rec.Count() == 0

func TestMetricsFinalFlushOnClose(t *testing.T) // MetricsInterval: time.Hour, 4 Bool calls, c.Close() → rec.Total("f","default") == 4
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -run TestMetrics ./sdk/go/`
Expected: FAIL, `unknown field App` / `MetricsInterval`

- [ ] **Step 3: Implement** the Produces block.

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add sdk/go
git commit -m "feat(sdk/go): report evaluation metrics and client identity"
```

---

### Task 6: Insights page and sparklines (UI)

**Files:**
- Create: `web/src/components/Sparkline.svelte`, `web/src/pages/Insights.svelte`
- Modify: `web/src/api.ts`, `web/src/pages/Flags.svelte`, `web/src/App.svelte` (menu item "Insights" in the "Feature flags" group and its page render, following how the other live pages are wired after B4/B5/M3)

**Interfaces:**
- Consumes: Task 4 routes; `GET /api/api-keys` (M2) to show key names; existing `api.ts` fetch wrapper (token header, 401 redirect).
- Produces in `api.ts`:
  - `type Point = { t: string; count: number }`, `type FlagInsights = { flag: string; from: string; to: string; granularity: 'hour' | 'day'; total: number; series: Point[]; envs: Record<string, number>; reasons: Record<string, number> }`
  - `type ClientInfo = { key_id: string; app: string; sdk: string; last_seen: string; requests_last_hour: number; instances: number }`
  - `type StaleFlag = { flag: string; project: string; kind: 'unused' | 'constant'; last_evaluated?: string; value?: unknown }`
  - `api.flagInsights(key: string, from?: Date, to?: Date): Promise<FlagInsights>`, `api.sparklines(days: number): Promise<Record<string, number[]>>`, `api.clients(): Promise<ClientInfo[]>`, `api.stale(): Promise<StaleFlag[]>`
  - `Sparkline.svelte`: props `{ values: number[]; width?: number; height?: number }` (defaults 80×20); renders one inline `<svg>` polyline scaled to the max; fewer than 2 values or all zero renders a flat baseline; has `role="img"` and `aria-label="<n> evaluations"`.
  - `Insights.svelte`: three sections on one page.
    - **Flag evaluations**: flag `<select>`, range `<select>` (24 hours / 7 days / 30 days / 1 year), total, a larger `Sparkline` of the series, and env and reason breakdown tables.
    - **Connected clients**: table with columns App, SDK, Key (name from api-keys, else id), Last seen, Requests/h, Instances.
    - **Stale flags**: table with columns Flag, Project, Why (`Not evaluated` or `Constant value <json>`), Last evaluated. Empty states read "No clients connected yet." / "No stale flags."
  - `Flags.svelte`: a "7d" column rendering `<Sparkline values={spark[flag.key] ?? []} />`; `spark` is loaded once with `api.sparklines(7)` and a failure there leaves the column empty instead of breaking the page.

- [ ] **Step 1: Implement** the files above.

- [ ] **Step 2: Run the gates**

Run: `cd web && npm run check && npm run build`
Expected: 0 errors, build succeeds.

- [ ] **Step 3: Browser smoke against the real binary**

```bash
cd web && npm run build && cd ..
BULLSHIP_DB=$(mktemp -d)/s.db BULLSHIP_ADMIN_TOKEN=bs_admin_smoke0000000000000000000 go run .
```
In the browser at http://localhost:8080: sign in with the admin token, then:
1. Flags → create flag `demo`, open it, enable it in production. In API keys create a **server** key for production and copy it.
2. In a shell: `for i in $(seq 20); do curl -s -XPOST localhost:8080/api/environments/production/evaluate/demo -H "Authorization: Bearer <server key>" -H 'X-Bullship-App: smoke' -H 'X-Bullship-Instance: pod-1' -d '{}'; done`.
3. Insights → "Connected clients" shows one row: app `smoke`, instances 1, requests/h ≥ 20, key name as created (immediately; in-memory).
4. Wait 65 s, reload Insights, pick `demo` + 24 hours: total 20, one `default` reason row, the sparkline has a non-flat last point. Flags page: the `7d` cell for `demo` shows a sparkline with a raised last point.
5. "Stale flags" shows "No stale flags." (the flag is new). Expected: all five observations hold; no console errors.

- [ ] **Step 4: Commit**

```bash
git add web/src
git commit -m "feat(web): insights page and flag sparklines"
```

---

### Task 7: Docs and spec status

**Files:**
- Modify: `docs/arc42.md`, `docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md`

**Interfaces:**
- Consumes: Tasks 1–6.
- Produces: documentation only.

- [ ] **Step 1: Update `docs/arc42.md`**
  - §3.2: rows for `POST /api/metrics` (server key) and `GET /api/insights/*` (admin reads); request headers `X-Bullship-App`, `X-Bullship-Instance`.
  - §5.2: `insights.go` block (Counters, ClientTracker, flush/rollup, insights handlers) and `sdk/go/metrics.go`.
  - §6: new runtime section "Evaluation counters": handler/SDK → `Counters.Inc` → 60 s `Scheduler.Every("insights.flush")` swap + one-tx upsert → hourly `insights.rollup` (raw 30 d, daily 400 d) → insight queries; includes the crash-loss bound and that `Close` flushes.
  - §8: crosscutting row "Analytics: lock-free counters, no Store lock, no disk on the evaluate path".
  - §9: ADR rows: "Counters in a `sync.Map` of atomics, drained with per-key swap-to-zero (entries never deleted)"; "Clients tracked in memory only".
  - §11: risks: ≤ 60 s count loss on crash; instance cap 1000 and client cap 10000; constant-flag detection ignores default changes inside the window; stream snapshots are not counted.
  - §12: glossary: connected client, stale flag (unused / constant), reason counter.
- [ ] **Step 2: Flip the spec status**: directly under the `### B8: Analytics and network view (after M2)` heading add the line `**Status: IMPLEMENTED.**` and, in the same section, note that clients are in memory only (not persisted) and that `GET /api/insights/sparklines` exists.
- [ ] **Step 3: Run the gates**

Run: `go vet ./... && go test -race ./... && (cd web && npm run check && npm run build)`
Expected: PASS

- [ ] **Step 4: Commit**

```bash
git add docs/arc42.md docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md
git commit -m "docs: arc42 and spec status for B8 analytics"
```

---

## Contract deviations

All are additive; nothing in the index is renamed or re-signed.

1. `ClientInfo` gains JSON tags: `key_id`, `app`, `sdk`, `last_seen`, `requests_last_hour`, `instances`. The index shows the struct without tags.
2. New route `GET /api/insights/sparklines?days=` (returns `{flag: [int64…]}`) so the Flags page needs one request, not one per flag. Add it to the B8 routes line.
3. Go SDK `Options` gains `App string` and `MetricsInterval time.Duration` (default 60 s, negative disables).
4. Schema: `flags` gains `created_at INTEGER NOT NULL DEFAULT 0` (backfilled to the migration time), set by `Store.PutFlag` on insert. Stale detection needs it to avoid flagging brand-new flags.
5. Spec says clients are "kept in memory and flushed every 60 s". Clients are in memory only; the 60 s tick only prunes entries unseen for 24 h. Nothing is persisted for them.
6. Private additions in `ClientTracker`: `newClientTracker(now func() time.Time)`, `List() []ClientInfo`, `Prune()`; 64-byte truncation of `app`/`sdk` and a 10000-client cap.
