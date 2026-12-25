package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redcapedev/bullship/internal/config"
)

type hookRequest struct {
	header http.Header
	body   []byte
}

type hookReceiver struct {
	*httptest.Server
	mu         sync.Mutex
	status     int
	retryAfter string
	location   string
	got        []hookRequest
}

func newReceiver(t *testing.T) *hookReceiver {
	t.Helper()
	rec := &hookReceiver{status: http.StatusOK}
	rec.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.mu.Lock()
		defer rec.mu.Unlock()
		rec.got = append(rec.got, hookRequest{r.Header.Clone(), body})
		if rec.retryAfter != "" {
			w.Header().Set("Retry-After", rec.retryAfter)
		}
		if rec.location != "" {
			w.Header().Set("Location", rec.location)
		}
		w.WriteHeader(rec.status)
	}))
	t.Cleanup(rec.Close)
	return rec
}

func (r *hookReceiver) answer(status int, retryAfter string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status, r.retryAfter = status, retryAfter
}

func (r *hookReceiver) requests() []hookRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}

func (r *hookReceiver) events(t *testing.T) []webhookEvent {
	t.Helper()
	var out []webhookEvent
	for _, req := range r.requests() {
		var p webhookPayload
		if err := json.Unmarshal(req.body, &p); err != nil {
			t.Fatalf("body %s: %v", req.body, err)
		}
		out = append(out, p.Events...)
	}
	return out
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func hookOf(t *testing.T, srv *httptest.Server, key string) Webhook {
	t.Helper()
	code, body := do(t, srv, "GET", "/api/webhooks", "")
	var hooks []Webhook
	if err := json.Unmarshal([]byte(body), &hooks); code != 200 || err != nil {
		t.Fatalf("list: %d %s %v", code, body, err)
	}
	for _, h := range hooks {
		if h.Key == key {
			return h
		}
	}
	t.Fatalf("webhook %s missing in %s", key, body)
	return Webhook{}
}

func createHook(t *testing.T, srv *httptest.Server, key, body string) string {
	t.Helper()
	code, resp := do(t, srv, "PUT", "/api/webhooks/"+key, body)
	var out struct{ Secret string }
	if err := json.Unmarshal([]byte(resp), &out); code != 200 || err != nil || !strings.HasPrefix(out.Secret, webhookSecretPrefix) {
		t.Fatalf("create %s: %d %s", key, code, resp)
	}
	return out.Secret
}

func mkFlags(t *testing.T, srv *httptest.Server, keys ...string) {
	t.Helper()
	for _, k := range keys {
		put(t, srv, "/api/flags/"+k, `{}`)
	}
}

func targets(events []webhookEvent, typ string) []string {
	out := []string{}
	for _, e := range events {
		if e.Type == typ {
			out = append(out, e.Flag)
		}
	}
	return out
}

func newestID(t *testing.T, a *App) int64 {
	t.Helper()
	var id int64
	mustNil(t, a.db.QueryRow(newestEventID).Scan(&id))
	return id
}

func cursorOf(t *testing.T, a *App, key string) int64 {
	t.Helper()
	var id int64
	mustNil(t, a.db.QueryRow(`SELECT cursor FROM webhooks WHERE key=?`, key).Scan(&id))
	return id
}

func TestWebhookDeliversInOrderAndSigned(t *testing.T) {
	_, srv := newTestApp(t)
	rec := newReceiver(t)
	mkFlags(t, srv, "before-hook")
	secret := createHook(t, srv, "all", `{"url":"`+rec.URL+`/in"}`)
	want := []string{}
	for i := range 130 {
		want = append(want, fmt.Sprintf("f%03d", i))
	}
	mkFlags(t, srv, want...)
	waitFor(t, "all events", func() bool { return len(targets(rec.events(t), "flag.created")) >= len(want) })
	events := rec.events(t)
	if got := targets(events, "flag.created"); !slices.Equal(got, want) {
		t.Fatalf("targets %v", got)
	}
	for i := 1; i < len(events); i++ {
		if events[i].ID <= events[i-1].ID {
			t.Fatalf("ids out of order at %d: %d after %d", i, events[i].ID, events[i-1].ID)
		}
	}
	for _, e := range events {
		if strings.HasPrefix(e.Type, "webhook.") {
			t.Fatalf("webhook event delivered: %+v", e)
		}
	}
	for _, req := range rec.requests() {
		var p webhookPayload
		mustNil(t, json.Unmarshal(req.body, &p))
		if len(p.Events) > webhookBatch {
			t.Fatalf("batch of %d", len(p.Events))
		}
		ts := req.header.Get("X-Bullship-Timestamp")
		if seconds, err := strconv.ParseInt(ts, 10, 64); err != nil || time.Since(time.Unix(seconds, 0)).Abs() > time.Minute {
			t.Fatalf("timestamp %q", ts)
		}
		if got := req.header.Get("X-Bullship-Signature"); got != signWebhook(secret, ts, req.body) || !strings.HasPrefix(got, "sha256=") {
			t.Fatalf("signature %q", got)
		}
		if len(req.header.Get("X-Bullship-Delivery")) != 32 {
			t.Fatalf("delivery id %q", req.header.Get("X-Bullship-Delivery"))
		}
		if bytes.Contains(req.body, []byte(`"ip"`)) || bytes.Contains(req.body, []byte(`user_agent`)) {
			t.Fatalf("request metadata sent: %s", req.body)
		}
	}
}

func TestWebhookSignatureFormula(t *testing.T) {
	mac := hmac.New(sha256.New, []byte("key"))
	mac.Write([]byte("1700000000.body"))
	if got, want := signWebhook("key", "1700000000", []byte("body")), "sha256="+hex.EncodeToString(mac.Sum(nil)); got != want {
		t.Fatalf("%s != %s", got, want)
	}
}

func TestWebhookFiltersAndPrivateData(t *testing.T) {
	a, srv := newTestApp(t)
	all, flags, projects := newReceiver(t), newReceiver(t), newReceiver(t)
	put(t, srv, "/api/projects/shop", `{"name":"Shop"}`)
	createHook(t, srv, "all", `{"url":"`+all.URL+`"}`)
	createHook(t, srv, "flags", `{"url":"`+flags.URL+`","events":["flag.created"]}`)
	createHook(t, srv, "shop", `{"url":"`+projects.URL+`","projects":["shop"]}`)
	put(t, srv, "/api/flags/in-default", `{}`)
	put(t, srv, "/api/flags/in-shop", `{"project":"shop"}`)
	if code, body := do(t, srv, "POST", "/api/users", `{"email":"ann@example.com","name":"ann@example.com","password":"password123","root_role":"viewer"}`); code != 200 {
		t.Fatal(code, body)
	}
	mkKey(t, srv, `{"name":"sdk","type":"server","env":"production","projects":["*"]}`)
	waitFor(t, "cursors", func() bool {
		return cursorOf(t, a, "all") == newestID(t, a) && cursorOf(t, a, "flags") == newestID(t, a) && cursorOf(t, a, "shop") == newestID(t, a)
	})
	if got := targets(flags.events(t), "flag.created"); !slices.Equal(got, []string{"in-default", "in-shop"}) || len(flags.events(t)) != 2 {
		t.Fatalf("type filter: %+v", flags.events(t))
	}
	for _, e := range projects.events(t) {
		if e.Project != "shop" {
			t.Fatalf("project filter: %+v", e)
		}
	}
	if got := targets(projects.events(t), "flag.created"); !slices.Equal(got, []string{"in-shop"}) {
		t.Fatalf("project filter: %v", got)
	}
	seen := map[string]bool{}
	for _, e := range all.events(t) {
		seen[e.Type] = true
		switch e.Type {
		case "user.created", "apikey.created":
			if e.Data != nil || e.Before != nil {
				t.Fatalf("private data sent: %+v", e)
			}
		case "flag.created":
			if e.Data == nil || e.Actor.Name != "BULLSHIP_ADMIN_TOKEN" {
				t.Fatalf("flag event: %+v", e)
			}
		}
	}
	if !seen["user.created"] || !seen["apikey.created"] {
		t.Fatalf("seen %v", seen)
	}
	for _, req := range all.requests() {
		if bytes.Contains(req.body, []byte("ann@example.com")) {
			t.Fatalf("e-mail sent: %s", req.body)
		}
	}
}

func TestWebhookRetryUsesBackoffAndRetryAfter(t *testing.T) {
	a, srv := newTestApp(t)
	clock := &fakeClock{t: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)}
	a.hooks.now = clock.now
	rec := newReceiver(t)
	rec.answer(http.StatusInternalServerError, "")
	createHook(t, srv, "h", `{"url":"`+rec.URL+`","events":["flag.created"]}`)
	before := newestID(t, a)
	mkFlags(t, srv, "one")
	wait := func(n int) Webhook {
		waitFor(t, fmt.Sprintf("attempt %d", n), func() bool {
			h := hookOf(t, srv, "h")
			return len(rec.requests()) == n && h.NextAttemptAt != nil && h.NextAttemptAt.After(clock.now())
		})
		return hookOf(t, srv, "h")
	}
	h := wait(1)
	if failed := workRuns(t, a, "webhook", "failed"); failed != "1" {
		t.Errorf("failed deliveries in the metrics: %s", failed)
	}
	first := h.NextAttemptAt.Sub(clock.now())
	if first < 5*time.Second || first > 7*time.Second || h.LastError != "the receiver answered 500" || h.FailingSince == nil {
		t.Fatalf("first wait %v %+v", first, h)
	}
	if cursorOf(t, a, "h") > before || before >= newestID(t, a) {
		t.Fatalf("cursor moved: %d", cursorOf(t, a, "h"))
	}
	time.Sleep(1500 * time.Millisecond)
	if n := len(rec.requests()); n != 1 {
		t.Fatalf("retried early: %d", n)
	}
	clock.advance(first)
	if second := wait(2).NextAttemptAt.Sub(clock.now()); second < 10*time.Second || second > 13*time.Second {
		t.Fatalf("second wait %v", second)
	}
	rec.answer(http.StatusTooManyRequests, "600")
	clock.advance(time.Minute)
	if third := wait(3).NextAttemptAt.Sub(clock.now()); third != 10*time.Minute {
		t.Fatalf("retry-after wait %v", third)
	}
	rec.answer(http.StatusServiceUnavailable, "86400")
	clock.advance(time.Hour)
	if fourth := wait(4).NextAttemptAt.Sub(clock.now()); fourth != webhookMaxWait {
		t.Fatalf("capped wait %v", fourth)
	}
	rec.answer(http.StatusNoContent, "")
	clock.advance(time.Hour)
	waitFor(t, "success", func() bool { return hookOf(t, srv, "h").LastDeliveryAt != nil })
	h = hookOf(t, srv, "h")
	if h.LastError != "" || h.FailingSince != nil || h.NextAttemptAt != nil || cursorOf(t, a, "h") != newestID(t, a) {
		t.Fatalf("after success %+v", h)
	}
	events := rec.events(t)
	if len(events) != 5 || events[0].ID != events[4].ID {
		t.Fatalf("redelivery %+v", events)
	}
}

func TestWebhookAttemptIsCountedOnce(t *testing.T) {
	a, srv := newTestApp(t)
	rec := newReceiver(t)
	createHook(t, srv, "h", `{"url":"`+rec.URL+`","events":["flag.created"]}`)
	mkFlags(t, srv, "one")
	waitFor(t, "a delivery", func() bool { return workRuns(t, a, "webhook", "ok") == "1" })
	_, err := a.db.Exec(`CREATE TRIGGER full BEFORE UPDATE ON webhooks BEGIN SELECT RAISE(ABORT,'disk full'); END`)
	mustNil(t, err)
	mkFlags(t, srv, "two")
	waitFor(t, "a failed store", func() bool { return workRuns(t, a, "webhook", "failed") == "1" })
	if ok := workRuns(t, a, "webhook", "ok"); ok != "1" {
		t.Fatalf("the attempt that was not stored counts as ok: %s", ok)
	}
}

func TestWebhookWaitLimits(t *testing.T) {
	for n := 1; n < 40; n++ {
		if got := webhookWait(n, 0); got < webhookFirstWait || got > webhookMaxWait {
			t.Fatalf("wait %d = %v", n, got)
		}
	}
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for value, want := range map[string]time.Duration{
		"": 0, "soon": 0, "-5": 0, "30": 30 * time.Second, "999999999999": webhookMaxWait,
		now.Add(time.Minute).Format(http.TimeFormat):  time.Minute,
		now.Add(-time.Minute).Format(http.TimeFormat): 0,
	} {
		if got := parseRetryAfter(value, now); got != want {
			t.Errorf("Retry-After %q = %v, want %v", value, got, want)
		}
	}
}

func TestWebhookDisabledAfter24Hours(t *testing.T) {
	a, srv := newTestApp(t)
	clock := &fakeClock{t: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)}
	a.hooks.now = clock.now
	rec := newReceiver(t)
	rec.answer(http.StatusBadRequest, "")
	createHook(t, srv, "h", `{"url":"`+rec.URL+`/T000/secret-path","events":["flag.created"]}`)
	mkFlags(t, srv, "one")
	for n, step := range []time.Duration{0, 12 * time.Hour, 11 * time.Hour, 2 * time.Hour} {
		clock.advance(step)
		waitFor(t, "attempt", func() bool {
			h := hookOf(t, srv, "h")
			return len(rec.requests()) == n+1 && h.NextAttemptAt != nil && h.NextAttemptAt.After(clock.now())
		})
		if enabled := hookOf(t, srv, "h").Enabled; enabled != (n < 3) {
			t.Fatalf("attempt %d enabled=%v", n+1, enabled)
		}
	}
	code, body := do(t, srv, "GET", "/api/events?type=webhook.disabled", "")
	if code != 200 || !strings.Contains(body, `"target":"h"`) || !strings.Contains(body, `"actor_type":"system"`) || strings.Contains(body, "secret-path") {
		t.Fatalf("audit %d %s", code, body)
	}
	rec.answer(http.StatusOK, "")
	put(t, srv, "/api/webhooks/h", `{"events":["flag.created"],"enabled":true}`)
	waitFor(t, "delivery after enable", func() bool { return hookOf(t, srv, "h").LastDeliveryAt != nil })
	if got := targets(rec.events(t), "flag.created"); got[len(got)-1] != "one" {
		t.Fatalf("backlog %v", got)
	}
}

func TestWebhookCursorSurvivesRestart(t *testing.T) {
	path := tmpDB(t)
	cfg := config.Config{DBPath: path, AdminToken: testAdminToken}
	open := func() (*App, *httptest.Server) {
		a, err := New(cfg)
		mustNil(t, err)
		return a, httptest.NewServer(a.Handler())
	}
	rec := newReceiver(t)
	a, srv := open()
	createHook(t, srv, "h", `{"url":"`+rec.URL+`","events":["flag.created"]}`)
	mkFlags(t, srv, "one")
	waitFor(t, "first", func() bool { return len(rec.requests()) == 1 && cursorOf(t, a, "h") == newestID(t, a) })
	rec.answer(http.StatusBadGateway, "")
	mkFlags(t, srv, "two")
	waitFor(t, "failure", func() bool { return hookOf(t, srv, "h").LastError != "" })
	srv.Close()
	mustNil(t, a.Close())
	rec.answer(http.StatusOK, "")
	a, srv = open()
	defer func() { srv.Close(); a.Close() }()
	mkFlags(t, srv, "three")
	waitFor(t, "rest", func() bool { return cursorOf(t, a, "h") == newestID(t, a) })
	if got := targets(rec.events(t), "flag.created"); !slices.Equal(got, []string{"one", "two", "two", "three"}) {
		t.Fatalf("targets %v", got)
	}
}

func TestWebhookSlowReceiverAndClose(t *testing.T) {
	a, srv := newTestApp(t)
	arrived, release := make(chan struct{}, 8), make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		arrived <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	defer close(release)
	fast := newReceiver(t)
	createHook(t, srv, "a-slow", `{"url":"`+slow.URL+`","events":["flag.created"]}`)
	createHook(t, srv, "b-fast", `{"url":"`+fast.URL+`","events":["flag.created"]}`)
	mkFlags(t, srv, "one")
	<-arrived
	mkFlags(t, srv, "two")
	waitFor(t, "fast receiver", func() bool { return len(targets(fast.events(t), "flag.created")) == 2 })
	start := time.Now()
	done := make(chan struct{})
	go func() {
		a.hooks.stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not abort the hanging request")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("stop took %v", time.Since(start))
	}
	h := hookOf(t, srv, "a-slow")
	if h.LastError != "" || h.LastDeliveryAt != nil || cursorOf(t, a, "a-slow") >= newestID(t, a) {
		t.Fatalf("aborted delivery was recorded: %+v", h)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestWebhookSecretsNeverLeave(t *testing.T) {
	logs := &syncBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	a, srv := newTestApp(t)
	rec := newReceiver(t)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	const hidden = "XyzPathToken"
	answers := []string{}
	call := func(method, path, body string) string {
		_, out := do(t, srv, method, path, body)
		answers = append(answers, out)
		return out
	}
	first := call("PUT", "/api/webhooks/h", `{"url":"`+rec.URL+`/services/`+hidden+`?t=`+hidden+`"}`)
	var created struct{ Secret string }
	mustNil(t, json.Unmarshal([]byte(first), &created))
	answers = answers[:0]
	call("PUT", "/api/webhooks/refused", `{"url":"`+closed.URL+`/`+hidden+`"}`)
	answers = answers[:0]
	mkFlags(t, srv, "one")
	waitFor(t, "refused", func() bool { return hookOf(t, srv, "refused").LastError == "the connection was refused" })
	call("POST", "/api/webhooks/refused/test", "")
	call("PUT", "/api/webhooks/h", `{"format":"slack"}`)
	call("POST", "/api/webhooks/h/test", "")
	if code, _ := do(t, srv, "POST", "/api/webhooks/h/rotate", ""); code != 200 {
		t.Fatalf("rotate: %d", code)
	}
	call("PUT", "/api/webhooks/h", `{"url":"ftp://x/`+hidden+`"}`)
	call("PUT", "/api/webhooks/h", `{"url":"http://user:`+hidden+`@example.com/"}`)
	call("PUT", "/api/webhooks/h", `{"url":"http://exa mple.com/`+hidden+`"}`)
	call("PUT", "/api/webhooks/h", `{"url":"http://example.com/%zz`+hidden+`"}`)
	call("GET", "/api/webhooks", "")
	call("DELETE", "/api/webhooks/refused", "")
	call("GET", "/api/events", "")
	call("GET", "/api/events/export", "")
	all := strings.Join(answers, "\n") + logs.String()
	for _, secret := range []string{hidden, webhookSecretPrefix, "/services/"} {
		if strings.Contains(all, secret) {
			t.Fatalf("%q leaked:\n%s", secret, all)
		}
	}
	var stored string
	mustNil(t, a.db.QueryRow(`SELECT url FROM webhooks WHERE key='h'`).Scan(&stored))
	if !strings.Contains(stored, hidden) {
		t.Fatalf("update without a URL lost it: %s", stored)
	}
	if h := hookOf(t, srv, "h"); h.Host != strings.TrimPrefix(rec.URL, "http://") || h.Format != formatSlack {
		t.Fatalf("%+v", h)
	}
}

func TestWebhookSecurityPermissions(t *testing.T) {
	_, srv := newTestApp(t)
	rec := newReceiver(t)
	createHook(t, srv, "h", `{"url":"`+rec.URL+`"}`)
	saKey := func(name, role string) string {
		code, body := do(t, srv, "POST", "/api/service-accounts", `{"name":"`+name+`","root_role":"`+role+`"}`)
		var sa struct{ ID int64 }
		if err := json.Unmarshal([]byte(body), &sa); code != 200 || err != nil {
			t.Fatal(code, body)
		}
		code, body = do(t, srv, "POST", fmt.Sprintf("/api/service-accounts/%d/keys", sa.ID), `{"name":"`+name+`"}`)
		var key struct{ Token string }
		if err := json.Unmarshal([]byte(body), &key); code != 200 || err != nil || key.Token == "" {
			t.Fatal(code, body)
		}
		return key.Token
	}
	denied := map[string]string{
		"editor service account": saKey("ed", "editor"),
		"viewer service account": saKey("vi", "viewer"),
		"server key":             mkKey(t, srv, `{"name":"sdk","type":"server","env":"production","projects":["*"]}`),
		"client key":             mkKey(t, srv, `{"name":"web","type":"client","env":"production","projects":["*"]}`),
	}
	routes := [][3]string{
		{"GET", "/api/webhooks", ""}, {"GET", "/api/webhook-events", ""},
		{"PUT", "/api/webhooks/h", `{"enabled":false}`}, {"PUT", "/api/webhooks/new", `{"url":"` + rec.URL + `"}`},
		{"POST", "/api/webhooks/h/test", ""}, {"DELETE", "/api/webhooks/h", ""},
		{"POST", "/api/webhooks/h/rotate", ""},
	}
	for name, token := range denied {
		for _, r := range routes {
			if code, body := doAs(t, srv, token, r[0], r[1], r[2]); code != http.StatusForbidden {
				t.Errorf("%s %s %s: %d %s", name, r[0], r[1], code, body)
			}
		}
	}
	for _, r := range routes {
		if code, _ := doAs(t, srv, "", r[0], r[1], r[2]); code != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s: %d", r[0], r[1], code)
		}
	}
	if !hookOf(t, srv, "h").Enabled {
		t.Fatal("a refused call changed the webhook")
	}
	for name, token := range map[string]string{
		"admin service account": saKey("root", "admin"),
		"admin key":             mkKey(t, srv, `{"name":"ops","type":"admin","projects":["*"]}`),
	} {
		if code, body := doAs(t, srv, token, "GET", "/api/webhooks", ""); code != 200 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
}

func TestWebhookSecurityAddresses(t *testing.T) {
	a, srv := newTestApp(t)
	for _, u := range []string{"http://169.254.169.254/x", "http://0.0.0.0/x", "http://[fe80::1]/x", "http://[fd00:ec2::254]/", "http://100.100.100.200/",
		"ftp://example.com/", "file:///etc/passwd", "http://a:b@example.com/", "http:///x", "http://example.com/" + strings.Repeat("a", maxWebhookURL), ""} {
		if code, body := do(t, srv, "PUT", "/api/webhooks/h", `{"url":"`+u+`"}`); code != http.StatusBadRequest {
			t.Errorf("%q: %d %s", u, code, body)
		}
	}
	target := newReceiver(t)
	redirect := newReceiver(t)
	redirect.answer(http.StatusTemporaryRedirect, "")
	redirect.location = target.URL
	createHook(t, srv, "h", `{"url":"`+redirect.URL+`"}`)
	_, body := do(t, srv, "POST", "/api/webhooks/h/test", "")
	if !strings.Contains(body, "the receiver answered 307") || len(target.requests()) != 0 {
		t.Fatalf("redirect: %s, %d", body, len(target.requests()))
	}
	_, err := a.db.Exec(`UPDATE webhooks SET url='http://169.254.169.254/latest' WHERE key='h'`)
	mustNil(t, err)
	if _, body := do(t, srv, "POST", "/api/webhooks/h/test", ""); !strings.Contains(body, "the address is not allowed") {
		t.Fatalf("blocked address: %s", body)
	}
}

func TestWebhookLimits(t *testing.T) {
	_, srv := newTestApp(t)
	for i := range maxWebhooks {
		createHook(t, srv, fmt.Sprintf("h%d", i), `{"url":"http://127.0.0.1:1/","enabled":false}`)
	}
	if code, body := do(t, srv, "PUT", "/api/webhooks/one-more", `{"url":"http://127.0.0.1:1/"}`); code != http.StatusConflict {
		t.Fatal(code, body)
	}
	for _, body := range []string{`{"format":"xml"}`, `{"events":["nope"]}`, `{"events":["webhook.created"]}`, `{"projects":["nope"]}`} {
		if code, out := do(t, srv, "PUT", "/api/webhooks/h0", body); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, code, out)
		}
	}
	if code, _ := do(t, srv, "POST", "/api/webhooks/nope/test", ""); code != http.StatusNotFound {
		t.Error("test", code)
	}
	if code, _ := do(t, srv, "DELETE", "/api/webhooks/nope", ""); code != http.StatusNotFound {
		t.Error("delete", code)
	}
}

func TestWebhookSlackBody(t *testing.T) {
	events := []webhookEvent{{Type: "flag.created", Target: "<!channel> & <http://x|y>\nsecond", Actor: webhookActor{Name: "a<b"}}}
	for range 24 {
		events = append(events, webhookEvent{Type: "flag.updated", Target: strings.Repeat("x", 500)})
	}
	raw, err := webhookBody(webhookRow{Webhook: Webhook{Key: "h", Format: formatSlack}}, events)
	mustNil(t, err)
	var msg map[string]string
	mustNil(t, json.Unmarshal(raw, &msg))
	lines := strings.Split(msg["text"], "\n")
	if len(msg) != 1 || len(lines) != 21 || lines[20] != "and 5 more" {
		t.Fatalf("%d lines: %s", len(lines), msg["text"])
	}
	if !strings.Contains(lines[0], "&lt;!channel&gt; &amp; &lt;http://x|y&gt; second by a&lt;b") || strings.ContainsAny(msg["text"], "<>") {
		t.Fatalf("escaping: %s", lines[0])
	}
	if len([]rune(lines[1])) > webhookSlackLineMax+1 {
		t.Fatalf("line of %d", len(lines[1]))
	}
}

func TestWebhookSkipsAheadAndSurvivesPurge(t *testing.T) {
	a, srv := newTestApp(t)
	rec := newReceiver(t)
	createHook(t, srv, "h", `{"url":"`+rec.URL+`","events":["flag.created"],"enabled":false}`)
	start := cursorOf(t, a, "h")
	mustNil(t, a.withTx(bg, func(tx *sql.Tx) error {
		for i := range webhookMaxBehind + 120 {
			if _, err := tx.Exec(`INSERT INTO events(at,actor_type,actor_id,actor_name,type,target,flag,data) VALUES(1,'system','system','system','flag.created','x',?,'{}')`,
				strconv.Itoa(i)); err != nil {
				return err
			}
		}
		return nil
	}))
	put(t, srv, "/api/webhooks/h", `{"events":["flag.created"],"enabled":true}`)
	waitFor(t, "skip", func() bool { return len(rec.requests()) > 0 })
	h := hookOf(t, srv, "h")
	skipped := newestID(t, a) - start - webhookMaxBehind
	if first := rec.events(t)[0]; h.Skipped != skipped || first.ID != start+skipped+1 {
		t.Fatalf("skipped %d want %d, first id %d", h.Skipped, skipped, first.ID)
	}
	waitFor(t, "backlog", func() bool { return cursorOf(t, a, "h") == newestID(t, a) })

	put(t, srv, "/api/webhooks/h", `{"events":["flag.created"],"enabled":false}`)
	mkFlags(t, srv, "lost")
	_, err := a.db.ExecContext(context.Background(), `DELETE FROM events`)
	mustNil(t, err)
	mkFlags(t, srv, "kept")
	sent := len(rec.requests())
	put(t, srv, "/api/webhooks/h", `{"events":["flag.created"],"enabled":true}`)
	waitFor(t, "after purge", func() bool { return len(rec.requests()) > sent && cursorOf(t, a, "h") == newestID(t, a) })
	got := targets(rec.events(t), "flag.created")
	if got[len(got)-1] != "kept" || slices.Contains(got, "lost") || hookOf(t, srv, "h").LastError != "" {
		t.Fatalf("after purge %v", got[len(got)-3:])
	}
}

func TestWebhookIdleDoesNotWrite(t *testing.T) {
	a, srv := newTestApp(t)
	rec := newReceiver(t)
	createHook(t, srv, "h", `{"url":"`+rec.URL+`"}`)
	mkFlags(t, srv, "one")
	waitFor(t, "delivery", func() bool { return cursorOf(t, a, "h") == newestID(t, a) })
	changes := func() (n int64) {
		mustNil(t, a.db.QueryRow(`SELECT total_changes()`).Scan(&n))
		return n
	}
	before := changes()
	time.Sleep(2500 * time.Millisecond)
	if after := changes(); after != before {
		t.Fatalf("idle server wrote %d rows", after-before)
	}
}

func TestWebhookSaysThatARunFailed(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/action-sets/s", actionSetBody(sa, 0))
	rec, slack := newReceiver(t), newReceiver(t)
	createHook(t, srv, "h", `{"url":"`+rec.URL+`","events":["action.run"]}`)
	createHook(t, srv, "slack", `{"url":"`+slack.URL+`","format":"slack","events":["action.run"]}`)
	for i, want := range []string{"ok", "failed"} {
		doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alertJSON(t))
		waitFor(t, "run "+want, func() bool { return len(rec.requests()) == i+1 && len(slack.requests()) == i+1 })
		var data struct {
			Status string `json:"status"`
		}
		mustNil(t, json.Unmarshal(rec.events(t)[i].Data, &data))
		if text := string(slack.requests()[i].body); data.Status != want || !strings.Contains(text, "action.run s "+want) {
			t.Errorf("want %s, got data %q and Slack %s", want, data.Status, text)
		}
		if code, _ := do(t, srv, "DELETE", "/api/flags/kill-switch", ""); code != 200 && i == 0 {
			t.Fatalf("delete flag: %d", code)
		}
	}
}

func TestWebhookDetailsOnlyForKnownTypes(t *testing.T) {
	for eventType, want := range map[string]bool{
		"flag.updated": true, "state.updated": true, "cr.applied": true, "release.paused": true, "experiment.started": true,
		"run.started": false, "pipeline.saved": false, "step.approved": false, "signal_endpoint.put": false, "action.run": true, "run.finished": true, "run.cancelled": false,
		"user.created": false, "apikey.created": false, "setting.updated": false, "service_account.created": false,
	} {
		if got := (webhookEvent{Type: eventType}).hasDetails(); got != want {
			t.Errorf("%s details = %v, want %v", eventType, got, want)
		}
	}
}

func TestWebhookStaysEnabledAfterFewFailures(t *testing.T) {
	a, srv := newTestApp(t)
	clock := &fakeClock{t: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)}
	a.hooks.now = clock.now
	rec := newReceiver(t)
	rec.answer(http.StatusBadRequest, "")
	createHook(t, srv, "h", `{"url":"`+rec.URL+`","events":["flag.created"]}`)
	mkFlags(t, srv, "one")
	for n, step := range []time.Duration{0, 48 * time.Hour} {
		clock.advance(step)
		waitFor(t, "attempt", func() bool {
			h := hookOf(t, srv, "h")
			return len(rec.requests()) == n+1 && h.NextAttemptAt != nil && h.NextAttemptAt.After(clock.now())
		})
	}
	if !hookOf(t, srv, "h").Enabled {
		t.Fatal("disabled after two failures")
	}
}

func TestWebhookSecretRotation(t *testing.T) {
	_, srv := newTestApp(t)
	rec := newReceiver(t)
	first := createHook(t, srv, "h", `{"url":"`+rec.URL+`","events":["flag.created"]}`)
	mkFlags(t, srv, "one")
	waitFor(t, "the first event", func() bool { return len(rec.requests()) == 1 })

	rec.answer(500, "")
	mkFlags(t, srv, "two")
	waitFor(t, "a failure", func() bool { return hookOf(t, srv, "h").FailingSince != nil })
	failed := len(rec.requests())
	rec.answer(200, "")
	code, body := do(t, srv, "POST", "/api/webhooks/h/rotate", "")
	var rotated struct {
		Webhook
		Secret string
	}
	mustNil(t, json.Unmarshal([]byte(body), &rotated))
	if code != 200 || rotated.Secret == first || !strings.HasPrefix(rotated.Secret, webhookSecretPrefix) ||
		!slices.Equal(rotated.Events, []string{"flag.created"}) || rotated.FailingSince != nil {
		t.Fatalf("%d %s", code, body)
	}
	waitFor(t, "the second event", func() bool { return hookOf(t, srv, "h").FailingSince == nil && len(rec.requests()) > failed })
	last := rec.requests()[failed]
	if last.header.Get("X-Bullship-Signature") != signWebhook(rotated.Secret, last.header.Get("X-Bullship-Timestamp"), last.body) {
		t.Fatal("the delivery is not signed with the new secret")
	}
	if got := targets(rec.events(t), "flag.created"); got[0] != "one" || slices.Contains(got[1:], "one") || got[len(got)-1] != "two" {
		t.Fatalf("targets %v", got)
	}

	put(t, srv, "/api/webhooks/h", `{"enabled":false}`)
	put(t, srv, "/api/flags/three", `{}`)
	if code, body := do(t, srv, "POST", "/api/webhooks/h/rotate", ""); code != 200 || !strings.Contains(body, `"enabled":false`) {
		t.Fatalf("disabled: %d %s", code, body)
	}
	if code, _ := do(t, srv, "POST", "/api/webhooks/ghost/rotate", ""); code != 404 {
		t.Fatalf("unknown webhook: %d", code)
	}
	if _, events := do(t, srv, "GET", "/api/events?type=webhook.rotated", ""); !strings.Contains(events, "webhook.rotated") || strings.Contains(events, webhookSecretPrefix) {
		t.Fatalf("events: %s", events)
	}
}

func TestWebhookSecretRotationDuringDelivery(t *testing.T) {
	_, srv := newTestApp(t)
	started, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var got []hookRequest
	rec := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, hookRequest{r.Header.Clone(), body})
		first := len(got) == 1
		mu.Unlock()
		if first {
			close(started)
			<-release
		}
	}))
	t.Cleanup(rec.Close)
	createHook(t, srv, "h", `{"url":"`+rec.URL+`","events":["flag.created"]}`)
	mkFlags(t, srv, "one")
	<-started
	code, body := do(t, srv, "POST", "/api/webhooks/h/rotate", "")
	close(release)
	var rotated struct{ Secret string }
	if err := json.Unmarshal([]byte(body), &rotated); code != 200 || err != nil {
		t.Fatalf("%d %s", code, body)
	}
	waitFor(t, "a second delivery", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) == 2
	})
	mu.Lock()
	defer mu.Unlock()
	if got[1].header.Get("X-Bullship-Signature") != signWebhook(rotated.Secret, got[1].header.Get("X-Bullship-Timestamp"), got[1].body) || !bytes.Contains(got[1].body, []byte(`"one"`)) {
		t.Fatalf("the event was not sent again with the new secret: %s", got[1].body)
	}
}
