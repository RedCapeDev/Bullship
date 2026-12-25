package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
)

const (
	streamHeartbeat    = 25 * time.Second
	streamWriteTimeout = 10 * time.Second
	maxStreamContext   = 8 << 10
)

// serveSSE is the shared SSE loop: subscribe before the first snapshot, send the
// snapshot (complete events), then send again on every change (deduplicated) and heartbeat.
func serveSSE(w http.ResponseWriter, r *http.Request, st *store.Store, heartbeat time.Duration, env string, snapshot func() ([]sseEvent, bool)) {
	if _, ok := st.Config(env, nil); !ok {
		http.Error(w, "environment not found: "+env, http.StatusNotFound)
		return
	}
	signals, cancel, ok := st.Broker.Subscribe(env)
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
	send := func(events ...sseEvent) bool {
		rc.SetWriteDeadline(time.Now().Add(streamWriteTimeout))
		for _, e := range events {
			if e.writeTo(w) != nil {
				return false
			}
		}
		return rc.Flush() == nil
	}
	ping := func() bool {
		rc.SetWriteDeadline(time.Now().Add(streamWriteTimeout))
		_, err := io.WriteString(w, ": ping\n\n")
		return err == nil && rc.Flush() == nil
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
	if !send(data...) {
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
			if !ok || slices.EqualFunc(data, lastSent, sseEvent.equal) {
				continue
			}
			if !send(data...) {
				return
			}
			lastSent = data
		case <-tick.C:
			sdkCallFrom(r.Context()).touch()
			if !ping() {
				return
			}
		}
	}
}

type sseEvent struct {
	name string
	data []byte
}

func (e sseEvent) equal(o sseEvent) bool { return e.name == o.name && bytes.Equal(e.data, o.data) }

func (e sseEvent) writeTo(w io.Writer) error {
	if _, err := io.WriteString(w, "event: "+e.name+"\ndata: "); err != nil {
		return err
	}
	if _, err := w.Write(e.data); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n\n")
	return err
}

type streamAssignment struct {
	Experiment string   `json:"experiment"`
	Unit       string   `json:"unit"`
	Variant    int      `json:"variant"`
	Metrics    []string `json:"metrics"`
}

func assignments(cfg *eval.Config, ctx map[string]any) map[string]streamAssignment {
	out := map[string]streamAssignment{}
	for key, flag := range cfg.Flags {
		if flag.Experiment == nil {
			continue
		}
		if _, _, a, _ := cfg.EvaluateAssigned(key, ctx); a != nil {
			out[key] = streamAssignment{a.Experiment, a.Unit, a.Variant, flag.Experiment.Metrics}
		}
	}
	return out
}

// streamHandler serves GET /api/environments/{env}/stream: the evaluated flag map for the
// request context, sent once on connect and again after every change to the environment.
func (a *App) streamHandler(heartbeat time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		env := r.PathValue("env")
		ctx := map[string]any{}
		raw := r.URL.Query().Get("context") // for EventSource, which cannot set a header
		if h := r.Header.Get("Bullship-Context"); h != "" {
			// The SDKs send the context here: a URL, with the user attributes in it,
			// ends up in proxy and ingress logs. Base64, because a header is ASCII.
			b, err := base64.StdEncoding.DecodeString(h)
			if err != nil {
				reply(w, nil, fmt.Errorf("%w: the Bullship-Context header must be base64", store.ErrInvalid))
				return
			}
			raw = string(b)
		}
		if raw != "" {
			// The context stays in memory and is evaluated again on every change for
			// the life of the stream, and a client key is public: keep it small.
			if len(raw) > maxStreamContext {
				reply(w, nil, fmt.Errorf("%w: context is larger than %d bytes", store.ErrInvalid, maxStreamContext))
				return
			}
			if err := json.Unmarshal([]byte(raw), &ctx); err != nil || ctx == nil {
				reply(w, nil, fmt.Errorf("%w: context must be a JSON object", store.ErrInvalid))
				return
			}
		}
		call := sdkCallFrom(r.Context())
		principal, _ := auth.PrincipalFrom(r.Context())
		experiments := r.Header.Get("Bullship-Experiments") == "1" && principal.KeyType == auth.KeyServer
		snapshot := func() ([]sseEvent, bool) {
			cfg, ok := a.store.Config(env, a.sdkProjects(r))
			if !ok {
				return nil, false
			}
			var out []sseEvent
			if experiments {
				data, err := json.Marshal(assignments(cfg, ctx))
				if err != nil {
					return nil, false
				}
				out = append(out, sseEvent{"experiments", data})
			}
			data, err := json.Marshal(cfg.EvaluateAll(ctx))
			if err != nil {
				return nil, false
			}
			call.countStream(env, cfg)
			return append(out, sseEvent{"flags", data}), true
		}
		serveSSE(w, r, a.store, heartbeat, env, snapshot)
	}
}

// configStreamHandler serves GET /api/environments/{env}/config/stream: the eval.Config
// for the request's projects, sent once on connect and again after every change.
func (a *App) configStreamHandler(heartbeat time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		env := r.PathValue("env")
		snapshot := func() ([]sseEvent, bool) {
			data, err := a.store.ConfigJSON(env, a.sdkProjects(r))
			return []sseEvent{{"config", data}}, err == nil
		}
		serveSSE(w, r, a.store, heartbeat, env, snapshot)
	}
}
