package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const (
	streamHeartbeat    = 25 * time.Second
	streamWriteTimeout = 10 * time.Second
	maxStreamContext   = 8 << 10
)

// Broker fans out coalescing wake-up signals per environment. Publish never blocks,
// so flag writers are independent of slow stream clients.
// ponytail: one goroutine + channel per connected client; fine for thousands, move to fan-out workers beyond that.
type Broker struct {
	mu     sync.Mutex
	subs   map[string]map[chan struct{}]struct{}
	n      int // subscribers across all environments
	max    int // 0: no cap. Set once, before the first Subscribe.
	closed bool
}

func newBroker() *Broker {
	return &Broker{subs: map[string]map[chan struct{}]struct{}{}}
}

// Subscribe returns a buffer-1 signal channel for env and an idempotent cancel.
// The channel is closed only by CloseEnv, Kick and Close, never by cancel.
// ok is false when the broker already holds max subscribers.
// ponytail: one cap for all keys, so one client key can use it all; cap per key
// (or rate-limit at the ingress) when tenants must be isolated from each other.
func (b *Broker) Subscribe(env string) (_ <-chan struct{}, cancel func(), ok bool) {
	ch := make(chan struct{}, 1)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		close(ch)
		return ch, func() {}, true
	}
	if b.max > 0 && b.n >= b.max {
		b.mu.Unlock()
		return nil, func() {}, false
	}
	b.n++
	if b.subs[env] == nil {
		b.subs[env] = map[chan struct{}]struct{}{}
	}
	b.subs[env][ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		// The channel is gone already after CloseEnv or Kick, which also took it off the count.
		if _, ok := b.subs[env][ch]; ok {
			delete(b.subs[env], ch)
			b.n--
			if len(b.subs[env]) == 0 {
				delete(b.subs, env)
			}
		}
		b.mu.Unlock()
	}, true
}

func (b *Broker) Publish(env string) {
	b.mu.Lock()
	wake(b.subs[env])
	b.mu.Unlock()
}

func (b *Broker) PublishAll() {
	b.mu.Lock()
	for _, m := range b.subs {
		wake(m)
	}
	b.mu.Unlock()
}

// wake sends a coalescing signal to every subscriber in m. (Named wake, not signal:
// main.go imports os/signal.)
func wake(m map[chan struct{}]struct{}) {
	for ch := range m {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// CloseEnv closes and forgets every subscriber channel of env.
func (b *Broker) CloseEnv(env string) {
	b.mu.Lock()
	for ch := range b.subs[env] {
		close(ch)
	}
	b.n -= len(b.subs[env])
	delete(b.subs, env)
	b.mu.Unlock()
}

// Kick ends every open stream; clients reconnect and authenticate again.
// Revoking a key calls it, because a stream is authenticated only when it opens.
func (b *Broker) Kick() {
	b.mu.Lock()
	for _, m := range b.subs {
		for ch := range m {
			close(ch)
		}
	}
	b.subs = map[string]map[chan struct{}]struct{}{}
	b.n = 0
	b.mu.Unlock()
}

// Close ends every stream for good: later Subscribe calls get a closed channel.
// Shutdown needs it: http.Server.Shutdown waits for handlers to return, and a
// stream handler never returns by itself.
func (b *Broker) Close() {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	b.Kick()
}

func (b *Broker) Len(env string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs[env])
}

// Total is the number of open streams across all environments.
func (b *Broker) Total() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.n
}

// serveSSE is the shared SSE loop: subscribe before the first snapshot, send the
// snapshot, then send again on every change (deduplicated) and heartbeat.
func serveSSE(w http.ResponseWriter, r *http.Request, st *Store, heartbeat time.Duration, env, event string, snapshot func() ([]byte, bool)) {
	if _, ok := st.Config(env, nil); !ok {
		http.Error(w, "environment not found: "+env, http.StatusNotFound)
		return
	}
	signals, cancel, ok := st.broker.Subscribe(env)
	if !ok {
		w.Header().Set("Retry-After", "5")
		http.Error(w, "too many open streams", http.StatusServiceUnavailable)
		return
	}
	defer cancel()

	// Every write gets a deadline, so a client that stopped reading is dropped
	// instead of pinning this goroutine. The deadline is cleared on return because
	// the connection may be reused for another request.
	rc := http.NewResponseController(w)
	defer rc.SetWriteDeadline(time.Time{})
	send := func(format string, a ...any) bool {
		rc.SetWriteDeadline(time.Now().Add(streamWriteTimeout))
		_, err := fmt.Fprintf(w, format, a...)
		return err == nil && rc.Flush() == nil
	}
	write := func(data []byte) bool { return send("event: %s\ndata: %s\n\n", event, data) }

	data, ok := snapshot()
	if !ok {
		http.Error(w, "environment not found: "+env, http.StatusNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	if !write(data) {
		return
	}
	lastSent := data

	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case _, ok := <-signals:
			if !ok {
				return
			}
			data, ok := snapshot()
			if !ok || bytes.Equal(data, lastSent) {
				continue
			}
			if !write(data) {
				return
			}
			lastSent = data
		case <-tick.C:
			if !send(": ping\n\n") {
				return
			}
		}
	}
}

// streamHandler serves GET /api/environments/{env}/stream: the evaluated flag map for the
// request context, sent once on connect and again after every change to the environment.
func streamHandler(st *Store, heartbeat time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		env := r.PathValue("env")
		ctx := map[string]any{}
		raw := r.URL.Query().Get("context") // for EventSource, which cannot set a header
		if h := r.Header.Get("Bullship-Context"); h != "" {
			// The SDKs send the context here: a URL, with the user attributes in it,
			// ends up in proxy and ingress logs. Base64, because a header is ASCII.
			b, err := base64.StdEncoding.DecodeString(h)
			if err != nil {
				reply(w, nil, fmt.Errorf("%w: the Bullship-Context header must be base64", ErrInvalid))
				return
			}
			raw = string(b)
		}
		if raw != "" {
			// The context stays in memory and is evaluated again on every change for
			// the life of the stream, and a client key is public: keep it small.
			if len(raw) > maxStreamContext {
				reply(w, nil, fmt.Errorf("%w: context is larger than %d bytes", ErrInvalid, maxStreamContext))
				return
			}
			if err := json.Unmarshal([]byte(raw), &ctx); err != nil || ctx == nil {
				reply(w, nil, fmt.Errorf("%w: context must be a JSON object", ErrInvalid))
				return
			}
		}
		projects := projectsFrom(r)
		snapshot := func() ([]byte, bool) {
			cfg, ok := st.Config(env, projects)
			if !ok {
				return nil, false
			}
			data, err := json.Marshal(cfg.EvaluateAll(ctx))
			return data, err == nil
		}
		serveSSE(w, r, st, heartbeat, env, "flags", snapshot)
	}
}

// configStreamHandler serves GET /api/environments/{env}/config/stream: the eval.Config
// for the request's projects, sent once on connect and again after every change.
func configStreamHandler(st *Store, heartbeat time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		env := r.PathValue("env")
		projects := projectsFrom(r)
		snapshot := func() ([]byte, bool) {
			cfg, ok := st.Config(env, projects)
			if !ok {
				return nil, false
			}
			data, err := json.Marshal(cfg)
			return data, err == nil
		}
		serveSSE(w, r, st, heartbeat, env, "config", snapshot)
	}
}
