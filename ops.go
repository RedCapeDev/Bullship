package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"sync/atomic"
	"time"
)

// ops is what an operator needs from a running server: probes, metrics, the access log.
type ops struct {
	started  time.Time
	requests [600]atomic.Int64 // finished requests by status code
}

// stamped is set at build time: -ldflags "-X main.stamped=v1.2.3". The image build
// has no .git directory, so the Go toolchain cannot find the version there.
var stamped string

// buildVersion is the stamped version, else the module version from the Go
// toolchain; "(devel)" for a local build.
func buildVersion() string {
	if stamped != "" {
		return stamped
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "(devel)"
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
		fmt.Fprintf(w, "# TYPE bullship_build_info gauge\nbullship_build_info{version=%q} 1\n", buildVersion())
		fmt.Fprintf(w, "# TYPE process_start_time_seconds gauge\nprocess_start_time_seconds %d\n", a.ops.started.Unix())
		fmt.Fprintf(w, "# TYPE bullship_stream_clients gauge\nbullship_stream_clients %d\n", a.store.broker.Total())
		// 0 means no cap. Alert when bullship_stream_clients comes near this value.
		fmt.Fprintf(w, "# TYPE bullship_stream_clients_max gauge\nbullship_stream_clients_max %d\n", a.cfg.MaxStreams)
		fmt.Fprint(w, "# TYPE bullship_http_requests_total counter\n")
		for code := range len(a.ops.requests) {
			if n := a.ops.requests[code].Load(); n > 0 {
				fmt.Fprintf(w, "bullship_http_requests_total{code=\"%d\"} %d\n", code, n)
			}
		}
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

// observe counts and logs every finished request. The log line carries the route
// pattern, never the URL: a stream URL can hold ?key=<token>. Successful requests
// log at debug, so the default level shows only failures, refused credentials and
// streams refused at the cap.
func (a *App) observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		if sw.code == 0 {
			sw.code = http.StatusOK
		}
		if sw.code < len(a.ops.requests) {
			a.ops.requests[sw.code].Add(1)
		}
		level := slog.LevelDebug
		switch {
		// 503 is the stream cap: load, not a fault in the server.
		case sw.code == http.StatusUnauthorized || sw.code == http.StatusForbidden || sw.code == http.StatusServiceUnavailable:
			level = slog.LevelWarn
		case sw.code >= 500:
			level = slog.LevelError
		}
		slog.Log(r.Context(), level, "request", "method", r.Method, "route", r.Pattern,
			"status", sw.code, "ms", time.Since(start).Milliseconds())
	})
}
