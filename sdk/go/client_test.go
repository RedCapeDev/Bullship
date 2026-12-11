package bullship

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bullship-industries/bullship/eval"
)

func cfgWith(version int64, enabled bool) *eval.Config {
	return &eval.Config{
		Version: version,
		Flags: map[string]eval.Flag{
			"f": {
				Key:     "f",
				Enabled: true,
				Default: json.RawMessage(`false`),
				Rules: []eval.Rule{{
					Conditions: []eval.Condition{{Attr: "country", Op: "in", Value: []any{"PL"}}},
					Value:      json.RawMessage(fmt.Sprintf("%t", enabled)),
				}},
			},
		},
	}
}

func cfgAgeRule(version int64) *eval.Config {
	return &eval.Config{
		Version: version,
		Flags: map[string]eval.Flag{
			"f": {
				Key:     "f",
				Enabled: true,
				Default: json.RawMessage(`false`),
				Rules: []eval.Rule{{
					Conditions: []eval.Condition{{Attr: "age", Op: "gt", Value: 18.0}},
					Value:      json.RawMessage(`true`),
				}},
			},
		},
	}
}

type fakeServer struct {
	t          *testing.T
	srv        *httptest.Server
	mu         sync.Mutex
	cfg        *eval.Config
	dropStream bool
	holdStream chan struct{}
	configHits atomic.Int64
	streamHits atomic.Int64
	updates    chan struct{}
	streamDone chan struct{}
	key        string
}

func newFakeServer(t *testing.T, cfg *eval.Config) *fakeServer {
	f := &fakeServer{
		t:          t,
		cfg:        cfg,
		updates:    make(chan struct{}, 32),
		streamDone: make(chan struct{}, 32),
		key:        "k",
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeServer) set(cfg *eval.Config) {
	f.mu.Lock()
	f.cfg = cfg
	f.mu.Unlock()
}

func (f *fakeServer) current() *eval.Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg
}

func (f *fakeServer) notify() {
	select {
	case f.updates <- struct{}{}:
	default:
	}
}

func (f *fakeServer) handle(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+f.key {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch {
	case r.URL.Path == "/api/environments/production/config/stream":
		f.streamHits.Add(1)
		if f.dropStream {
			http.Error(w, "stream unavailable", http.StatusInternalServerError)
			return
		}
		if f.holdStream != nil {
			<-f.holdStream
		}
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		writeConfigEvent(w, f.current())
		for {
			select {
			case <-r.Context().Done():
				select {
				case f.streamDone <- struct{}{}:
				default:
				}
				return
			case <-f.updates:
				writeConfigEvent(w, f.current())
			}
		}
	case r.URL.Path == "/api/environments/production/config":
		f.configHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(f.current())
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

func writeConfigEvent(w http.ResponseWriter, cfg *eval.Config) {
	b, err := json.Marshal(cfg)
	if err != nil {
		return
	}
	fmt.Fprintf(w, "event: config\ndata: %s\n\n", b)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func waitReady(t *testing.T, c *Client) {
	t.Helper()
	select {
	case <-c.Ready():
	case <-time.After(2 * time.Second):
		t.Fatal("client not ready")
	}
}

func TestBeforeReadyReturnsNotReady(t *testing.T) {
	f := newFakeServer(t, cfgWith(1, true))
	f.holdStream = make(chan struct{})
	errs := make(chan error, 16)
	c, err := New(context.Background(), Options{URL: f.srv.URL, Key: "k", Env: "production", PollInterval: 10 * time.Millisecond, OnError: func(e error) {
		select {
		case errs <- e:
		default:
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	v, reason, ok := c.Value("f", nil)
	if string(v) != "" || reason != "not_ready" || ok {
		t.Fatalf("got %q %q %v", v, reason, ok)
	}
	if got := c.Bool("f", nil, true); got != true {
		t.Fatalf("Bool before ready = %v", got)
	}
	close(f.holdStream)
	waitReady(t, c)
	if got := c.Bool("f", map[string]any{"country": "PL"}, false); got != true {
		t.Fatalf("Bool after ready = %v", got)
	}
}

func TestStreamUpdateApplied(t *testing.T) {
	f := newFakeServer(t, cfgWith(1, true))
	c, err := New(context.Background(), Options{URL: f.srv.URL, Key: "k", Env: "production", PollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitReady(t, c)
	f.set(cfgWith(2, false))
	f.notify()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !c.Bool("f", map[string]any{"country": "PL"}, true) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("stream update not applied")
}

func TestFallsBackToPolling(t *testing.T) {
	f := newFakeServer(t, cfgWith(1, true))
	f.dropStream = true
	c, err := New(context.Background(), Options{URL: f.srv.URL, Key: "k", Env: "production", PollInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitReady(t, c)
	f.set(cfgWith(2, false))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !c.Bool("f", map[string]any{"country": "PL"}, true) {
			if f.configHits.Load() > 1 {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("polling fallback failed after %d hits", f.configHits.Load())
}

// The fake stream sends one config and then nothing, not even a heartbeat. The
// client must give up on it and open a new one.
func TestQuietStreamIsReplaced(t *testing.T) {
	old := staleAfter
	staleAfter = 100 * time.Millisecond
	t.Cleanup(func() { staleAfter = old })
	f := newFakeServer(t, cfgWith(1, true))
	errs := make(chan error, 16)
	c, err := New(context.Background(), Options{URL: f.srv.URL, Key: "k", Env: "production", PollInterval: 10 * time.Millisecond, OnError: func(e error) {
		select {
		case errs <- e:
		default:
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitReady(t, c)
	select {
	case e := <-errs:
		if !strings.Contains(e.Error(), "sent nothing") {
			t.Fatalf("error = %v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a quiet stream was kept")
	}
	deadline := time.Now().Add(2 * time.Second)
	for f.streamHits.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("no new stream after a quiet one")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestBackoffIsRandomAndCapped(t *testing.T) {
	seen := map[time.Duration]bool{}
	long := false
	for range 100 {
		d := backoff(0, 30*time.Second)
		if d < 0 || d >= time.Second {
			t.Fatalf("attempt 0 waits %v", d)
		}
		seen[d] = true
		if d := backoff(40, 30*time.Second); d < 0 || d >= 30*time.Second {
			t.Fatalf("attempt 40 waits %v, over the limit", d)
		}
		if d := backoff(3, 10*time.Millisecond); d >= 10*time.Millisecond {
			t.Fatalf("a limit under 1 s is not kept: %v", d)
		}
		long = long || backoff(4, 30*time.Second) > time.Second
	}
	if len(seen) < 50 {
		t.Fatalf("%d different waits in 100: not random", len(seen))
	}
	if !long {
		t.Fatal("the limit does not grow: attempt 4 never waited more than 1 s")
	}
}

func TestUnknownFlag(t *testing.T) {
	f := newFakeServer(t, cfgWith(1, true))
	c, err := New(context.Background(), Options{URL: f.srv.URL, Key: "k", Env: "production", PollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitReady(t, c)
	v, reason, ok := c.Value("zzz", nil)
	if string(v) != "" || reason != "not_found" || ok {
		t.Fatalf("got %q %q %v", v, reason, ok)
	}
	if got := c.Bool("zzz", nil, true); got != true {
		t.Fatalf("Bool unknown = %v", got)
	}
}

func TestBoolNormalizesContext(t *testing.T) {
	f := newFakeServer(t, cfgAgeRule(1))
	c, err := New(context.Background(), Options{URL: f.srv.URL, Key: "k", Env: "production", PollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitReady(t, c)
	if got := c.Bool("f", map[string]any{"age": 30}, false); got != true {
		t.Fatalf("Bool with int context = %v", got)
	}
}

func TestBadKeyReportsError(t *testing.T) {
	f := newFakeServer(t, cfgWith(1, true))
	errs := make(chan error, 16)
	c, err := New(context.Background(), Options{URL: f.srv.URL, Key: "wrong", Env: "production", PollInterval: 10 * time.Millisecond, OnError: func(e error) {
		select {
		case errs <- e:
		default:
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case e := <-errs:
		if !strings.Contains(e.Error(), "401") {
			t.Fatalf("error = %v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no error reported")
	}
	select {
	case <-c.Ready():
		t.Fatal("Ready closed with bad key")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestCloseStopsStream(t *testing.T) {
	f := newFakeServer(t, cfgWith(1, true))
	c, err := New(context.Background(), Options{URL: f.srv.URL, Key: "k", Env: "production", PollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	waitReady(t, c)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.streamDone:
	case <-time.After(1 * time.Second):
		t.Fatal("stream request context not cancelled")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestNewValidates(t *testing.T) {
	cases := []struct {
		name string
		o    Options
	}{
		{"empty URL", Options{Key: "k", Env: "production"}},
		{"empty Key", Options{URL: "http://x", Env: "production"}},
		{"empty Env", Options{URL: "http://x", Key: "k"}},
	}
	for _, c := range cases {
		if _, err := New(context.Background(), c.o); err == nil {
			t.Errorf("%s: expected error", c.name)
		}
	}
}

// The key must not follow a redirect to another origin.
func TestRedirectToOtherOriginKeepsKeyHome(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked.Store(true)
		}
	}))
	defer other.Close()
	var hits atomic.Int64
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()
	errs := make(chan error, 16)
	c, err := New(context.Background(), Options{URL: redirector.URL, Key: "k", Env: "production", PollInterval: 10 * time.Millisecond, OnError: func(e error) {
		select {
		case errs <- e:
		default:
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case e := <-errs:
		if !strings.Contains(e.Error(), "refusing a redirect") {
			t.Fatalf("error = %v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the redirect was not refused")
	}
	if leaked.Load() {
		t.Fatal("the key reached the other origin")
	}
}

// A stream line that never ends must fail, not grow without limit.
func TestReadLineRefusesAnEndlessLine(t *testing.T) {
	if _, err := readLine(bufio.NewReader(strings.NewReader(strings.Repeat("x", 100))), 10); err == nil {
		t.Fatal("a line over the limit was accepted")
	}
	got, err := readLine(bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", 40)+"\nrest"), 16), 100)
	if err != nil || got != strings.Repeat("x", 40)+"\n" {
		t.Fatalf("got %q, %v", got, err)
	}
}

// An environment name is one path segment, whatever it contains.
func TestEnvIsEscapedInThePath(t *testing.T) {
	paths := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case paths <- r.URL.EscapedPath():
		default:
		}
		http.Error(w, "no", http.StatusNotFound)
	}))
	defer srv.Close()
	c, err := New(context.Background(), Options{URL: srv.URL, Key: "k", Env: "a/../b?x", PollInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case p := <-paths:
		if p != "/api/environments/a%2F..%2Fb%3Fx/config/stream" {
			t.Fatalf("path = %s", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no request")
	}
}
