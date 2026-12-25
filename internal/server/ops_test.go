package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redcapedev/bullship/internal/config"
	"github.com/redcapedev/bullship/internal/store"
)

func TestProbesAndMetrics(t *testing.T) {
	app, srv := newTestApp(t)
	for _, p := range []string{"/livez", "/readyz"} {
		if code, _ := doAs(t, srv, "", "GET", p, ""); code != 200 {
			t.Fatalf("%s: %d", p, code)
		}
	}
	do(t, srv, "GET", "/api/flags", "")
	rec := httptest.NewRecorder()
	app.metricsHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	// Probes are not counted: the one API call is the only request.
	for _, want := range []string{"bullship_build_info{", "bullship_stream_clients 0", `bullship_http_requests_total{code="200"} 1`} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %q:\n%s", want, body)
		}
	}
	for _, work := range []string{"action_set", "webhook", "cr.apply", "release.advance", "insights.flush", "audit.purge"} {
		if !strings.Contains(body, fmt.Sprintf("bullship_background_runs_total{work=%q,result=\"failed\"} 0\n", work)) {
			t.Errorf("no failed series for %s before the first failure:\n%s", work, body)
		}
	}
}

func workRuns(t *testing.T, a *App, work, result string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	a.metricsHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	_, after, _ := strings.Cut(rec.Body.String(), fmt.Sprintf("bullship_background_runs_total{work=%q,result=%q} ", work, result))
	count, _, _ := strings.Cut(after, "\n")
	return count
}

func TestBackgroundRunsAreCounted(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/action-sets/s", actionSetBody(sa, 0))
	fire := func() { doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alertJSON(t)) }
	fire()
	if ok, failed := workRuns(t, a, "action_set", "ok"), workRuns(t, a, "action_set", "failed"); ok != "1" || failed != "0" {
		t.Errorf("after a good run: ok %s, failed %s", ok, failed)
	}
	if code, _ := do(t, srv, "DELETE", "/api/flags/kill-switch", ""); code != 200 {
		t.Fatalf("delete flag: %d", code)
	}
	fire()
	if ok, failed := workRuns(t, a, "action_set", "ok"), workRuns(t, a, "action_set", "failed"); ok != "1" || failed != "1" {
		t.Errorf("after a failed run: ok %s, failed %s", ok, failed)
	}
}

// A stream is authenticated only when it opens, so revoking a key must end open streams.
func TestRevokeEndsOpenStreams(t *testing.T) {
	app, srv := newTestApp(t)
	tk := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	const path = "/api/environments/production/config/stream"
	r, cancel := openSSE(t, srv, path, tk)
	defer cancel()
	if ev, _, err := readEvent(t, r); err != nil || ev != "config" {
		t.Fatalf("first event: %q %v", ev, err)
	}
	if code, _ := do(t, srv, "DELETE", "/api/api-keys/"+app.auth.Keys()[0].ID, ""); code != 200 {
		t.Fatalf("revoke: %d", code)
	}
	if _, err := io.Copy(io.Discard, r); err != nil { // returns when the server ends the stream
		t.Fatalf("stream after revoke: %v", err)
	}
	if code, _ := doAs(t, srv, tk, "GET", path, ""); code != 401 {
		t.Fatalf("reconnect with the revoked key: %d", code)
	}
}

// The stream context is kept and re-evaluated for the life of the stream: it has a size cap.
func TestStreamContextIsCapped(t *testing.T) {
	_, srv := newTestApp(t)
	tk := mkKey(t, srv, `{"name":"c","type":"client","env":"production"}`)
	big := `%7B%22a%22%3A%22` + strings.Repeat("x", maxStreamContext) + `%22%7D`
	if code, _ := doAs(t, srv, tk, "GET", "/api/environments/production/stream?context="+big, ""); code != 400 {
		t.Fatalf("oversized context: %d", code)
	}
}

// At the cap a new stream is refused with 503; a place opens when a stream ends.
func TestStreamCap(t *testing.T) {
	app, srv := newTestApp(t)
	app.store.Broker.Max = 1
	const path = "/api/environments/production/config/stream"
	r, cancel := openSSE(t, srv, path, testAdminToken)
	if ev, _, err := readEvent(t, r); err != nil || ev != "config" {
		t.Fatalf("first stream: %q %v", ev, err)
	}
	req, _ := http.NewRequest("GET", srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+testAdminToken)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 503 || res.Header.Get("Retry-After") == "" {
		t.Fatalf("second stream at the cap: %d, Retry-After %q", res.StatusCode, res.Header.Get("Retry-After"))
	}
	cancel()
	for app.store.Broker.Total() != 0 { // the handler returns a moment after the client leaves
		time.Sleep(5 * time.Millisecond)
	}
	r2, cancel2 := openSSE(t, srv, path, testAdminToken)
	defer cancel2()
	if ev, _, err := readEvent(t, r2); err != nil || ev != "config" {
		t.Fatalf("stream after a place opened: %q %v", ev, err)
	}
}

// The SIGTERM path: cancelling the context must end open streams, return well
// inside the shutdown timeout, and release the database for the next start.
func TestServeShutsDownCleanly(t *testing.T) {
	cfg := config.Config{DBPath: filepath.Join(t.TempDir(), "s.db"), AdminToken: testAdminToken}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, cfg, ln) }()

	// A stream keeps its request headers in memory, so the server caps their size.
	big, _ := http.NewRequest("GET", "http://"+ln.Addr().String()+"/api/flags", nil)
	big.Header.Set("X-Junk", strings.Repeat("x", 2*maxHeaderBytes))
	if res, err := http.DefaultClient.Do(big); err != nil || res.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("oversized headers: %v %v", res, err)
	}

	req, _ := http.NewRequest("GET", "http://"+ln.Addr().String()+"/api/environments/production/config/stream", nil)
	req.Header.Set("Authorization", "Bearer "+testAdminToken)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if _, err := io.ReadFull(res.Body, make([]byte, 1)); err != nil { // the snapshot arrived: the stream is live
		t.Fatal(err)
	}

	start := time.Now()
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return within 5 s of shutdown")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("shutdown took %v with one idle stream", d)
	}
	if _, err := io.Copy(io.Discard, res.Body); err != nil {
		t.Errorf("the stream did not end cleanly: %v", err)
	}
	app, err := New(cfg)
	if err != nil {
		t.Fatalf("restart after shutdown: %v", err)
	}
	app.Close()
}

// Every process keeps its own in-memory copy, so a second server on one file must not start.
func TestSecondServerIsRefused(t *testing.T) {
	app, _ := newTestApp(t)
	a2, err := New(app.cfg)
	if err == nil {
		a2.Close()
		t.Fatal("a second server started on the same database")
	}
	if !strings.Contains(err.Error(), "in use") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// A write that is stalled in SQLite must not block evaluation.
func TestReadsDoNotWaitOnDisk(t *testing.T) {
	app, _ := newTestApp(t)
	tx, err := app.db.Begin() // takes the only connection: the next write blocks in SQLite
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	wrote := make(chan error, 1)
	go func() { wrote <- app.store.PutFlag(context.Background(), store.FlagDef{Key: "f"}) }()
	time.Sleep(50 * time.Millisecond) // let the writer reach the database
	read := make(chan bool, 1)
	go func() {
		_, ok := app.store.Config("production", nil)
		read <- ok
	}()
	select {
	case ok := <-read:
		if !ok {
			t.Fatal("the production environment is missing")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a read waited behind a write that is stalled on disk")
	}
	tx.Rollback()
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
}

// An empty PUT must not wipe a flag's state.
func TestPutStateRequiresBody(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	if code, _ := do(t, srv, "PUT", "/api/environments/production/flags/f", ""); code != 400 {
		t.Fatalf("empty body: %d", code)
	}
	if _, body := do(t, srv, "GET", "/api/flags", ""); !strings.Contains(body, `"enabled":true`) {
		t.Fatalf("the state was reset: %s", body)
	}
}

// The access log names the route pattern and never the URL, which can carry ?key=<token>.
func TestAccessLogHidesToken(t *testing.T) {
	app, _ := newTestApp(t)
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	const secret = "bs_client_notarealkeynotarealkey00"
	req := httptest.NewRequest("GET", "/api/environments/production/stream?key="+secret, nil)
	app.Handler().ServeHTTP(httptest.NewRecorder(), req) // synchronous: the line is written on return
	line := buf.String()
	if !strings.Contains(line, `"route":"GET /api/environments/{env}/stream"`) || !strings.Contains(line, `"status":401`) {
		t.Fatalf("log line: %s", line)
	}
	if strings.Contains(line, secret) {
		t.Fatalf("the token is in the log: %s", line)
	}
}

// Authenticate, the usage flush and Keys run concurrently in production; -race checks them here.
func TestKeyMetadataRace(t *testing.T) {
	app, srv := newTestApp(t)
	tk := mkKey(t, srv, `{"name":"k","type":"server","env":"production"}`)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				req := httptest.NewRequest("GET", "http://x/api/environments/production/config", nil)
				req.Header.Set("Authorization", "Bearer "+tk)
				if _, err := app.auth.Authenticate(req); err != nil {
					t.Error(err)
					return
				}
				if err := app.auth.FlushUsed(context.Background()); err != nil {
					t.Error(err)
					return
				}
				app.auth.Keys()
			}
		}()
	}
	wg.Wait()
}

func TestAuditRowForAdminChange(t *testing.T) {
	app, srv := newTestApp(t)
	count := func() int {
		var n int
		if err := app.db.QueryRow(`SELECT count(*) FROM events`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	do(t, srv, "GET", "/api/projects", "")
	do(t, srv, "PUT", "/api/projects/BAD KEY", `{}`)
	if n := count(); n != 0 {
		t.Fatalf("rows after GET and a refused change = %d, want 0", n)
	}
	put(t, srv, "/api/projects/p1", `{"name":"P1"}`)
	var at int64
	var typ, target, id, name, data string
	var actorType string
	if err := app.db.QueryRow(`SELECT at, type, target, actor_type, actor_id, actor_name, data FROM events`).Scan(&at, &typ, &target, &actorType, &id, &name, &data); err != nil {
		t.Fatal(err)
	}
	if at < 1e12 {
		t.Fatalf("at = %d, want unix milliseconds", at)
	}
	if typ != "project.created" || target != "p1" || actorType != "api_key" || id != "env-token" || name != "BULLSHIP_ADMIN_TOKEN" {
		t.Fatalf("row = %q %q %q %q %q", typ, target, actorType, id, name)
	}
	if !strings.Contains(data, `"name":"P1"`) {
		t.Fatalf("data = %s", data)
	}
}
