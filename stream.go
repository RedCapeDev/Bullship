package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const streamHeartbeat = 25 * time.Second

// Broker fans out coalescing wake-up signals per environment. Publish never blocks,
// so flag writers are independent of slow stream clients.
// ponytail: one goroutine + channel per connected client; fine for thousands, move to fan-out workers beyond that.
type Broker struct {
	mu   sync.Mutex
	subs map[string]map[chan struct{}]struct{}
}

func newBroker() *Broker {
	return &Broker{subs: map[string]map[chan struct{}]struct{}{}}
}

// Subscribe returns a buffer-1 signal channel for env and an idempotent cancel.
// The channel is closed only by CloseEnv, never by cancel.
func (b *Broker) Subscribe(env string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	b.mu.Lock()
	if b.subs[env] == nil {
		b.subs[env] = map[chan struct{}]struct{}{}
	}
	b.subs[env][ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		if m, ok := b.subs[env]; ok {
			delete(m, ch)
			if len(m) == 0 {
				delete(b.subs, env)
			}
		}
		b.mu.Unlock()
	}
}

func (b *Broker) Publish(env string) {
	b.mu.Lock()
	signal(b.subs[env])
	b.mu.Unlock()
}

func (b *Broker) PublishAll() {
	b.mu.Lock()
	for _, m := range b.subs {
		signal(m)
	}
	b.mu.Unlock()
}

func signal(m map[chan struct{}]struct{}) {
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
	delete(b.subs, env)
	b.mu.Unlock()
}

func (b *Broker) Len(env string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs[env])
}

// serveSSE is the shared SSE loop: subscribe before the first snapshot, send the
// snapshot, then send again on every change (deduplicated) and heartbeat.
func serveSSE(w http.ResponseWriter, r *http.Request, st *Store, heartbeat time.Duration, env, event string, snapshot func() ([]byte, bool)) {
	if _, ok := st.Config(env, nil); !ok {
		http.Error(w, "environment not found: "+env, http.StatusNotFound)
		return
	}
	signals, cancel := st.broker.Subscribe(env)
	defer cancel()

	write := func(data []byte) bool {
		_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		return err == nil && http.NewResponseController(w).Flush() == nil
	}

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
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil || http.NewResponseController(w).Flush() != nil {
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
		if raw := r.URL.Query().Get("context"); raw != "" {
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
