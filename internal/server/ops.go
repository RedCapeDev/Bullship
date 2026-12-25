package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redcapedev/bullship/internal/audit"
	"github.com/redcapedev/bullship/internal/auth"
)

// ops is what an operator needs from a running server: probes, metrics, the access log.
type ops struct {
	started  time.Time
	requests [600]atomic.Int64 // finished requests by status code

	workMu sync.Mutex
	work   map[string]*workCount
}

type workCount struct{ ok, failed int64 }

const (
	workActionSet = "action_set"
	workWebhook   = "webhook"
)

func (o *ops) trackWork(names ...string) {
	o.workMu.Lock()
	defer o.workMu.Unlock()
	o.work = make(map[string]*workCount, len(names))
	for _, name := range names {
		o.work[name] = &workCount{}
	}
}

func (o *ops) countWork(name string, ok bool) {
	o.workMu.Lock()
	defer o.workMu.Unlock()
	if o.work[name] == nil {
		o.work[name] = &workCount{}
	}
	if ok {
		o.work[name].ok++
	} else {
		o.work[name].failed++
	}
}

func (o *ops) writeWork(w io.Writer) {
	o.workMu.Lock()
	defer o.workMu.Unlock()
	fmt.Fprint(w, "# TYPE bullship_background_runs_total counter\n")
	for _, name := range slices.Sorted(maps.Keys(o.work)) {
		n := o.work[name]
		fmt.Fprintf(w, "bullship_background_runs_total{work=%q,result=\"ok\"} %d\n", name, n.ok)
		fmt.Fprintf(w, "bullship_background_runs_total{work=%q,result=\"failed\"} %d\n", name, n.failed)
	}
}

// probeRoutes adds /livez (the process serves HTTP) and /readyz (send it traffic).
// Both answer ok today: the data is loaded before the listener opens, and at
// shutdown the listener closes at once. They stay two routes because Kubernetes
// asks two questions, and the answers will differ when a mode has to sync first.
// Neither touches SQLite: reads come from memory, so a slow disk must not take the
// pod out of the Service.
func (a *App) probeRoutes(mux *http.ServeMux) {
	ok := func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") }
	mux.HandleFunc("GET /livez", ok)
	mux.HandleFunc("GET /readyz", ok)
}

// metricsHandler writes the Prometheus text format by hand.
// ponytail: counters and gauges only; switch to client_golang when histograms are needed.
func (a *App) metricsHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		fmt.Fprintf(w, "# TYPE bullship_build_info gauge\nbullship_build_info{version=%q} 1\n", Version)
		fmt.Fprintf(w, "# TYPE process_start_time_seconds gauge\nprocess_start_time_seconds %d\n", a.ops.started.Unix())
		fmt.Fprintf(w, "# TYPE bullship_stream_clients gauge\nbullship_stream_clients %d\n", a.store.Broker.Total())
		// 0 means no cap. Alert when bullship_stream_clients comes near this value.
		fmt.Fprintf(w, "# TYPE bullship_stream_clients_max gauge\nbullship_stream_clients_max %d\n", a.cfg.MaxStreams)
		fmt.Fprint(w, "# TYPE bullship_http_requests_total counter\n")
		for code := range len(a.ops.requests) {
			if n := a.ops.requests[code].Load(); n > 0 {
				fmt.Fprintf(w, "bullship_http_requests_total{code=\"%d\"} %d\n", code, n)
			}
		}
		var work bytes.Buffer
		a.ops.writeWork(&work)
		work.WriteTo(w)
	})
}

// statusWriter records the status code. Unwrap keeps http.ResponseController working;
// streams need it for Flush and write deadlines.
type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// caller is who made the request. observe puts an empty one in the request
// context; require fills it in once the token is checked.
type caller struct {
	auth.Principal
	adminRoute bool // the route takes admin keys only: a change to the configuration
}

type callerKey struct{}

// observe counts and logs every finished request. The log line carries the route
// pattern, never the URL: a stream URL can hold ?key=<token>. Successful requests
// log at debug, so the default level shows only failures, refused credentials and
// streams refused at the cap.
//
// A change that an admin made gets one more line, "audit", at info: who changed
// what. It names the key, never the token.
func (a *App) observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		who := &caller{}
		ctx := audit.WithRequest(r.Context(), audit.Request{IP: clientIP(r, a.cfg.TrustedProxies), UserAgent: r.UserAgent()})
		r = r.WithContext(context.WithValue(ctx, callerKey{}, who))
		next.ServeHTTP(sw, r)
		if sw.code == 0 {
			sw.code = http.StatusOK
		}
		if sw.code < len(a.ops.requests) {
			a.ops.requests[sw.code].Add(1)
		}
		logRequest(r, who, sw.code, start)
	})
}

func logRequest(r *http.Request, who *caller, code int, start time.Time, extra ...slog.Attr) {
	level := slog.LevelDebug
	switch {
	// 503 is the stream cap: load, not a fault in the server.
	case code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusServiceUnavailable:
		level = slog.LevelWarn
	case code >= 500:
		level = slog.LevelError
	}
	more := make([]any, len(extra))
	for i, a := range extra {
		more[i] = a
	}
	slog.Log(r.Context(), level, "request", append([]any{"method", r.Method, "route", r.Pattern,
		"status", code, "ms", time.Since(start).Milliseconds(), "key_id", who.ID}, more...)...)
	if who.adminRoute && r.Method != http.MethodGet && code < 400 {
		// The path has only keys of flags, environments and projects and the ids
		// of API keys. remote is the proxy when there is one.
		slog.Info("audit", append([]any{"key_id", who.ID, "key_name", who.Name, "method", r.Method,
			"route", r.Pattern, "path", r.URL.Path, "status", code, "remote", r.RemoteAddr}, more...)...)
	}
}
