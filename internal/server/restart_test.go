package server

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bullship-industries/bullship/internal/config"
	bullship "github.com/bullship-industries/bullship/sdk/go"
)

// streamClock is a client's transport. It records when the client asked for each
// config stream that opened.
type streamClock struct {
	mu     sync.Mutex
	opened []time.Time
}

func (s *streamClock) RoundTrip(r *http.Request) (*http.Response, error) {
	asked := time.Now()
	res, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && res.StatusCode == 200 && strings.HasSuffix(r.URL.Path, "/config/stream") {
		s.mu.Lock()
		s.opened = append(s.opened, asked)
		s.mu.Unlock()
	}
	return res, err
}

// firstAfter returns the first time a stream opened after t.
func (s *streamClock) firstAfter(t time.Time) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.opened {
		if o.After(t) {
			return o, true
		}
	}
	return time.Time{}, false
}

// Restart the server under 50 Go SDK clients. Every client must come back, no
// client may see a flag change while the server is down, and the clients must
// not all come back at the same moment.
func TestSDKClientsSurviveARestart(t *testing.T) {
	const n = 50
	cfg := config.Config{DBPath: filepath.Join(t.TempDir(), "r.db"), AdminToken: testAdminToken}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	start := func(ln net.Listener) func() {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- Serve(ctx, cfg, ln) }()
		return sync.OnceFunc(func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("serve: %v", err)
			}
		})
	}
	stop := start(ln)
	t.Cleanup(func() { stop() }) // the server that runs at the end; after the clients close

	admin := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}} // no connection outlives a server
	put := func(path, body string) {
		t.Helper()
		req, _ := http.NewRequest("PUT", "http://"+addr+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+testAdminToken)
		res, err := admin.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode/100 != 2 {
			t.Fatalf("PUT %s: %d", path, res.StatusCode)
		}
	}
	put("/api/flags/f", `{"description":"x"}`)
	put("/api/environments/production/flags/f", `{"enabled":true,"default":true}`)

	clocks := make([]*streamClock, n)
	clients := make([]*bullship.Client, n)
	for i := range n {
		clocks[i] = &streamClock{}
		c, err := bullship.New(context.Background(), bullship.Options{URL: "http://" + addr, Key: testAdminToken, Env: "production", HTTPClient: &http.Client{Transport: clocks[i]}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		clients[i] = c
	}
	for i, c := range clients {
		select {
		case <-c.Ready():
		case <-time.After(5 * time.Second):
			t.Fatalf("client %d got no config", i)
		}
	}

	// Read the flag on every client, from before the stop until all are back.
	var wrong atomic.Int64
	quit, watched := make(chan struct{}), make(chan struct{})
	stopWatch := sync.OnceFunc(func() { close(quit); <-watched })
	t.Cleanup(stopWatch) // before the clients close, also after a t.Fatal
	go func() {
		defer close(watched)
		for {
			select {
			case <-quit:
				return
			default:
			}
			for _, c := range clients {
				if !c.Bool("f", nil, false) {
					wrong.Add(1)
				}
			}
			time.Sleep(time.Millisecond)
		}
	}()

	stop()
	down := time.Now() // the old server is gone: a stream opened after this is on the new one
	time.Sleep(200 * time.Millisecond)
	// The port is free, but the OS can give it to an outgoing connection for a moment.
	for try := 0; ; try++ {
		if ln, err = net.Listen("tcp", addr); err == nil {
			break
		}
		if try == 40 {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop = start(ln)

	back := make([]time.Duration, n)
	deadline := time.Now().Add(15 * time.Second)
	for i, clock := range clocks {
		for {
			if at, ok := clock.firstAfter(down); ok {
				back[i] = at.Sub(down)
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("client %d did not open a new stream", i)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	stopWatch()
	if w := wrong.Load(); w > 0 {
		t.Fatalf("a client read the flag as false %d times while the server restarted", w)
	}

	// Full jitter spreads the clients over about a second. A fixed wait brings
	// them back within a few milliseconds of each other.
	slices.Sort(back)
	for i := range back {
		j := i
		for j < n && back[j]-back[i] < 100*time.Millisecond {
			j++
		}
		if j-i > n/2 {
			t.Fatalf("%d of %d clients came back within the same 100 ms: %v", j-i, n, back)
		}
	}
	t.Logf("clients came back %v to %v after the restart", back[0].Round(time.Millisecond), back[n-1].Round(time.Millisecond))

	// The new streams are live: a change reaches every client.
	put("/api/environments/production/flags/f", `{"enabled":true,"default":false}`)
	deadline = time.Now().Add(2 * time.Second)
	for i, c := range clients {
		for c.Bool("f", nil, true) {
			if time.Now().After(deadline) {
				t.Fatalf("client %d did not get the change", i)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}
