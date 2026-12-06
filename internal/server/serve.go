package server

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/bullship-industries/bullship/internal/config"
)

// shutdownTimeout is how long in-flight requests get to finish. Keep it below the
// pod's terminationGracePeriodSeconds (30 s by default).
const shutdownTimeout = 10 * time.Second

const maxHeaderBytes = 32 << 10

// Version is the build version in the start log line and in the metrics. The
// command sets it before Serve.
var Version = "(devel)"

// Serve runs until ctx is cancelled, then shuts down in order: end the streams,
// let in-flight requests finish, close the database.
// ln is for tests; nil means listen on cfg.Addr.
func Serve(ctx context.Context, cfg config.Config, ln net.Listener) error {
	app, err := New(cfg)
	if err != nil {
		return err
	}
	defer func() {
		if err := app.Close(); err != nil {
			slog.Warn("close", "err", err)
		}
	}()
	if err := app.engine.Start(ctx); err != nil {
		return err
	}
	if ln == nil {
		if ln, err = net.Listen("tcp", cfg.Addr); err != nil {
			return err
		}
	}
	// No ReadTimeout or WriteTimeout: either one would cut a stream. Streams set a
	// deadline per write, and decode sets one per request body.
	// MaxHeaderBytes: the request line and the headers stay in memory for the life
	// of a stream, and the default of 1 MiB would let one stream hold that much.
	// 32 KiB still fits the largest stream context after URL encoding.
	srv := &http.Server{Handler: app.Handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: maxHeaderBytes}
	errc := make(chan error, 2)
	go func() { errc <- srv.Serve(ln) }()
	if cfg.MetricsAddr != "" {
		msrv := &http.Server{Addr: cfg.MetricsAddr, Handler: app.metricsHandler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: maxHeaderBytes}
		go func() { errc <- msrv.ListenAndServe() }()
		defer msrv.Close()
	}
	slog.Info("listening", "addr", ln.Addr().String(), "version", Version)

	select {
	case err := <-errc:
		srv.Close() // no handler may run while the deferred app.Close closes the database
		return err
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	// No drain delay before the listener closes: with one replica there is no other
	// pod to drain to, so a delay would only move the outage. Add one with replicas.
	app.store.Broker.Close() // Shutdown waits for handlers, and a stream never ends by itself
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		srv.Close()
		return err
	}
	return nil
}
