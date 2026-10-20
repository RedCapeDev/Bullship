# B1 Live Flag Stream Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Clients subscribe to `GET /api/environments/{env}/stream` and receive the evaluated flag map for their context immediately and again after every change to that environment. This is a capability that Unleash only offers through Enterprise Edge.

**Architecture:** `stream.go` has a per-environment `Broker`. It sends coalescing wake-up signals through buffered channels of size 1, so writers never block. Store write methods publish after the in-memory update succeeds. The SSE handler re-evaluates from memory on every wake-up and writes one `flags` event, plus a `: ping` heartbeat.

**Tech Stack:** Go stdlib only (`net/http`, `http.ResponseController`), `modernc.org/sqlite` (existing), plain `testing` + `net/http/httptest`.

**Spec:** [docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md](../specs/2026-10-20-beyond-unleash-oss-design.md) §6 B1; interface contract: [milestones index](2026-10-20-milestones-index.md) ("M1: produces", "B1: produces").

**Precondition:** Milestone 1 (flags & environments) has merged, as described in [docs/superpowers/plans/2026-10-20-m1-flags-environments.md](2026-10-20-m1-flags-environments.md). `App`/`newApp`/`(*App).Handler`, `Store.EvaluateAll`, the `Store` write methods `PutFlag`/`DeleteFlag`/`PutEnv`/`DeleteEnv`/`PutState`, and `helpers_test.go` (`newTestApp`, `do`, `put`) exist.

## Global Constraints

- No new Go dependencies.
- The read path takes the Store `RLock` only and never does SQLite I/O.
- Writers never block on stream clients: `Publish` is non-blocking.
- Write order unchanged: SQLite first, then the in-memory map, **then** publish.
- Environment keys match `^[a-z0-9._-]{1,64}$` (M1). Unknown env gives 404.
- Event wire format: `event: flags\ndata: <single-line JSON object>\n\n`. Heartbeat: `: ping\n\n` every 25 s (`streamHeartbeat`).
- Response headers: `Content-Type: text/event-stream`, `Cache-Control: no-cache`, `X-Accel-Buffering: no`.
- Errors are plain-text via `http.Error` (index global rule).
- Known ceilings get a `ponytail:` comment (one goroutine per connected client).

## Review Focus

1. A client that stops reading must not stall flag writes. Coalescing test in Task 1; handler only ever waits on its own channel.
2. A client that disconnects must not leak its subscription. `TestStreamUnsubscribesOnDisconnect` in Task 3.
3. Deleting the environment a client is streaming must end the stream cleanly, not hang it. `TestStreamEndsWhenEnvDeleted` in Task 3.
4. Deleting a flag must drop it from the next event. `TestStreamDropsDeletedFlag` in Task 3.
5. A change landing between connect and first snapshot must not be lost. The handler subscribes **before** taking the snapshot (Task 3, Step 3). Any change after subscribe triggers another event.

---

### Task 1: Broker

**Files:**
- Create: `stream.go`
- Test: `stream_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces:
  - `type Broker struct` (mutex-guarded `map[string]map[chan struct{}]struct{}`)
  - `func newBroker() *Broker`
  - `func (b *Broker) Subscribe(env string) (<-chan struct{}, func())`: channel has buffer 1; the returned cancel removes the subscription and is idempotent. It never closes the channel.
  - `func (b *Broker) Publish(env string)`: non-blocking send to each subscriber of `env`; skips subscribers whose buffer is already full.
  - `func (b *Broker) PublishAll()`: `Publish` for every env with subscribers.
  - `func (b *Broker) CloseEnv(env string)`: closes and forgets every subscriber channel of `env`.
  - `func (b *Broker) Len(env string) int`: number of subscribers.

- [ ] **Step 1: Write the failing tests** in `stream_test.go`

```go
func TestBrokerCoalesces(t *testing.T) {
	b := newBroker()
	ch, cancel := b.Subscribe("production")
	defer cancel()
	b.Publish("production"); b.Publish("production"); b.Publish("production")
	if len(ch) != 1 { t.Fatalf("pending signals = %d, want 1", len(ch)) }
}

func TestBrokerIsolatesEnvs(t *testing.T) {
	b := newBroker()
	prod, c1 := b.Subscribe("production"); defer c1()
	stg, c2 := b.Subscribe("staging"); defer c2()
	b.Publish("staging")
	if len(prod) != 0 || len(stg) != 1 { t.Fatalf("prod=%d stg=%d, want 0/1", len(prod), len(stg)) }
	b.PublishAll()
	if len(prod) != 1 { t.Fatal("PublishAll did not reach production") }
}

func TestBrokerCancelAndClose(t *testing.T) {
	b := newBroker()
	ch, cancel := b.Subscribe("staging")
	b.CloseEnv("staging")
	if _, ok := <-ch; ok { t.Fatal("channel not closed by CloseEnv") }
	cancel() // after CloseEnv: must not panic
	cancel() // idempotent
	if n := b.Len("staging"); n != 0 { t.Fatalf("Len = %d, want 0", n) }
	_, cancel2 := b.Subscribe("staging")
	cancel2()
	b.Publish("staging") // no subscribers: must not panic
	if n := b.Len("staging"); n != 0 { t.Fatalf("Len after cancel = %d, want 0", n) }
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -run TestBroker ./...`
Expected: FAIL, `undefined: newBroker`

- [ ] **Step 3: Implement `Broker` in `stream.go`** with the signatures above. Use one `sync.Mutex`. `Publish` uses `select { case ch <- struct{}{}: default: }`. Add the comment `// ponytail: one goroutine + channel per connected client; fine for thousands, move to fan-out workers beyond that.`

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add stream.go stream_test.go
git commit -m "feat(stream): add per-environment change broker"
```

---

### Task 2: Store publishes changes

**Files:**
- Modify: `store.go` (`Store` struct, `newStore`, write methods)
- Test: `stream_test.go`

**Interfaces:**
- Consumes: `Broker` (Task 1); from M1: `newTestApp`, `do`, `put`, `App.store`, `Store.EvaluateAll`.
- Produces:
  - `Store.broker *Broker`, initialised in `newStore` with `newBroker()`.
  - Publishing in each M1 write method, after the successful in-memory update and while still holding the write lock:
    - `PutState` → `s.broker.Publish(env)`
    - `PutFlag` → `s.broker.PublishAll()`
    - `DeleteFlag` → `s.broker.PublishAll()`
    - `DeleteEnv` → `s.broker.CloseEnv(env)`
    - `PutEnv` → no publish (a new env has no subscribers).
  - A failed write (SQLite error, `ErrConflict` for the last env, validation) publishes nothing.

- [ ] **Step 1: Write the failing tests** in `stream_test.go`

```go
func TestStorePublishesOnWrites(t *testing.T) {
	app, srv := newTestApp(t)
	st := app.store
	prod, c1 := st.broker.Subscribe("production"); defer c1()
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	stg, c2 := st.broker.Subscribe("staging"); defer c2()
	if len(prod) != 0 || len(stg) != 0 { t.Fatal("PutEnv must not publish") }

	put(t, srv, "/api/flags/f", `{"description":"x"}`) // definition put → PublishAll
	if len(prod) != 1 || len(stg) != 1 { t.Fatalf("PutFlag: prod=%d stg=%d, want 1/1", len(prod), len(stg)) }
	<-prod; <-stg

	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	if len(prod) != 1 || len(stg) != 0 { t.Fatalf("PutState: prod=%d stg=%d, want 1/0", len(prod), len(stg)) }
	<-prod

	if code, _ := do(t, srv, "DELETE", "/api/flags/f", ""); code/100 != 2 { t.Fatalf("delete flag: %d", code) }
	if len(prod) != 1 || len(stg) != 1 { t.Fatal("DeleteFlag did not PublishAll") }
	<-prod; <-stg

	if code, _ := do(t, srv, "DELETE", "/api/environments/staging", ""); code/100 != 2 { t.Fatalf("delete env: %d", code) }
	if _, ok := <-stg; ok { t.Fatal("DeleteEnv did not close staging subscribers") }
	if len(prod) != 0 { t.Fatal("DeleteEnv must not signal other envs") }
}

func TestStoreFailedWritePublishesNothing(t *testing.T) {
	app, srv := newTestApp(t)
	ch, cancel := app.store.broker.Subscribe("production"); defer cancel()
	if code, _ := do(t, srv, "PUT", "/api/environments/production/flags/missing", `{"enabled":true,"default":true}`); code/100 == 2 {
		t.Fatalf("state write for unknown flag succeeded: %d", code)
	}
	if len(ch) != 0 { t.Fatal("failed write published") }
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -run TestStore ./...`
Expected: FAIL, `app.store.broker undefined`

- [ ] **Step 3: Implement**: add the `broker *Broker` field to `Store`, set it in `newStore`, and add the publish calls listed in Interfaces to the M1 write methods in `store.go`. No other behaviour changes.

- [ ] **Step 4: Run to verify pass** (M1 tests must still pass)

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add store.go stream_test.go
git commit -m "feat(stream): publish store changes per environment"
```

---

### Task 3: SSE endpoint

**Files:**
- Modify: `stream.go`, `app.go` (route in `(*App).Handler`)
- Modify: `docs/arc42.md` (§3.2 interface row, §6 new "6.4 Live flag stream", Q3 in §10.2, §5.2 block row for `stream.go`)
- Modify: `docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md` (§6 B1 status → implemented)
- Test: `stream_test.go`

**Interfaces:**
- Consumes: `Broker`, `Store.broker`, `Store.EvaluateAll` (M1), `newTestApp`, `do`, `put` (M1).
- Produces:
  - `const streamHeartbeat = 25 * time.Second`
  - `func streamHandler(st *Store, heartbeat time.Duration) http.HandlerFunc`
  - Route in `(*App).Handler`: `mux.HandleFunc("GET /api/environments/{env}/stream", streamHandler(a.store, streamHeartbeat))`, registered before the UI catch-all.

- [ ] **Step 1: Write the failing tests** in `stream_test.go`. Private helpers:
  - `readEvent(t *testing.T, r *bufio.Reader) (event, data string, err error)`: reads lines until a blank line, skips `:`-comment lines, returns the `event:` and `data:` values; fails the test if nothing arrives within 2 s (read in a goroutine, `select` on `time.After`).
  - `openStream(t *testing.T, srv *httptest.Server, env, ctxJSON string) (*http.Response, *bufio.Reader, context.CancelFunc)`: GET `srv.URL + "/api/environments/" + env + "/stream"`, adding `?context=` + `url.QueryEscape(ctxJSON)` when `ctxJSON != ""`, on a cancellable request context.

```go
func TestStreamSendsSnapshotThenUpdate(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	_, r, cancel := openStream(t, srv, "production", `{"country":"PL"}`); defer cancel()
	if ev, data, _ := readEvent(t, r); ev != "flags" || data != `{"f":false}` { t.Fatalf("snapshot %q %q", ev, data) }
	put(t, srv, "/api/environments/production/flags/f",
		`{"enabled":true,"default":false,"rules":[{"conditions":[{"attr":"country","op":"in","value":["PL"]}],"value":true}]}`)
	if _, data, _ := readEvent(t, r); data != `{"f":true}` { t.Fatalf("update %q", data) }
}

func TestStreamIsolatesEnvironments(t *testing.T) // PUT env staging; stream production; staging state write → no event on production within 200 ms; production write → event
func TestStreamDropsDeletedFlag(t *testing.T)      // flag on, stream, DELETE /api/flags/f → next data == `{}`
func TestStreamEndsWhenEnvDeleted(t *testing.T)    // PUT env staging, stream it, DELETE /api/environments/staging → readEvent returns io.EOF
func TestStreamErrors(t *testing.T)                // unknown env → 404; context `[1]` → 400; context `nope` → 400; no context param → 200
func TestStreamUnsubscribesOnDisconnect(t *testing.T) // cancel request ctx → app.store.broker.Len("production") == 0 within 1 s (poll every 10 ms)
func TestStreamHeadersAndHeartbeat(t *testing.T)   // own mux + httptest.NewServer with streamHandler(app.store, 20*time.Millisecond); assert the 3 headers; a raw ": ping" line arrives
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -run TestStream ./...`
Expected: FAIL. The stream route is unregistered, so the first GET gets the UI file server's response instead of `text/event-stream`, and `undefined: streamHandler`.

- [ ] **Step 3: Implement `streamHandler`** in `stream.go`, in this order:
  1. Parse the `context` query. An empty value gives an empty map. Otherwise `json.Unmarshal` into `map[string]any`; on error reply 400.
  2. `Subscribe(env)` **before** taking the first snapshot, and `defer cancel()`.
  3. `EvaluateAll`. If the env is unknown, reply 404.
  4. Set the headers, write the snapshot event, and flush with `http.NewResponseController(w).Flush()`. Return if flushing fails.
  5. Loop on `select`:
     - `r.Context().Done()` → return.
     - Signal channel closed → return.
     - Signal received → `EvaluateAll` again (return if the env is now unknown), then write and flush the event.
     - Ticker (`heartbeat`) → write and flush `: ping\n\n`.

  Register the route in `(*App).Handler` in `app.go`.

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS

- [ ] **Step 5: Smoke run against the real binary**

```bash
cd web && npm run build && cd ..
BULLSHIP_DB=$(mktemp -d)/s.db go run . &
curl -sX PUT localhost:8080/api/flags/demo -d '{"description":"d"}'
curl -N "localhost:8080/api/environments/production/stream?context=%7B%7D" &
curl -sX PUT localhost:8080/api/environments/production/flags/demo -d '{"enabled":true,"default":true}'
```
Expected: the `curl -N` output shows `event: flags` / `data: {"demo":false}` and then `data: {"demo":true}` immediately after the PUT. Kill both background jobs afterwards.

- [ ] **Step 6: Update docs**
  - `docs/arc42.md` §3.2: add a row for the SSE interface.
  - §5.2: add a `stream.go` block row (Broker + SSE handler).
  - Add a new §6.4 describing the connect → snapshot → change → event flow, coalescing and heartbeat.
  - §10.2 Q3: change the target to "connected stream clients receive the new value in the next event; no polling".
  - Spec §6 B1: flip the status to implemented.

- [ ] **Step 7: Commit**

```bash
git add stream.go app.go stream_test.go docs/arc42.md docs/superpowers/specs/2026-10-20-beyond-unleash-oss-design.md
git commit -m "feat(stream): SSE endpoint for live flag values per environment"
```
