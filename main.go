package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

// shutdownTimeout is how long in-flight requests get to finish. Keep it below the
// pod's terminationGracePeriodSeconds (30 s by default).
const shutdownTimeout = 10 * time.Second

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version":
			fmt.Println(buildVersion())
		case "healthcheck":
			os.Exit(healthcheck(os.Args[2:]))
		default:
			fmt.Fprintln(os.Stderr, "usage: bullship [version | healthcheck [url]]")
			os.Exit(2)
		}
		return
	}
	if err := run(); err != nil {
		slog.Error("exit", "err", err)
		os.Exit(1)
	}
}

func run() error {
	var level slog.LevelVar
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: &level})))
	cfg, err := configFromEnv()
	if err != nil {
		return err
	}
	level.Set(cfg.LogLevel)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	return serve(ctx, cfg, nil)
}

// serve runs until ctx is cancelled, then shuts down in order: end the streams,
// let in-flight requests finish, close the database.
// ln is for tests; nil means listen on cfg.Addr.
func serve(ctx context.Context, cfg Config, ln net.Listener) error {
	app, err := newApp(cfg)
	if err != nil {
		return err
	}
	defer func() {
		if err := app.Close(); err != nil {
			slog.Warn("close", "err", err)
		}
	}()
	if ln == nil {
		if ln, err = net.Listen("tcp", cfg.Addr); err != nil {
			return err
		}
	}
	// No ReadTimeout or WriteTimeout: either one would cut a stream. Streams set a
	// deadline per write, and decode sets one per request body.
	srv := &http.Server{Handler: app.Handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 2 * time.Minute}
	errc := make(chan error, 2)
	go func() { errc <- srv.Serve(ln) }()
	if cfg.MetricsAddr != "" {
		msrv := &http.Server{Addr: cfg.MetricsAddr, Handler: app.metricsHandler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 2 * time.Minute}
		go func() { errc <- msrv.ListenAndServe() }()
		defer msrv.Close()
	}
	slog.Info("listening", "addr", ln.Addr().String(), "version", buildVersion())

	select {
	case err := <-errc:
		srv.Close() // no handler may run while the deferred app.Close closes the database
		return err
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	// No drain delay before the listener closes: with one replica there is no other
	// pod to drain to, so a delay would only move the outage. Add one with replicas.
	app.store.broker.Close() // Shutdown waits for handlers, and a stream never ends by itself
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		srv.Close()
		return err
	}
	return nil
}

// healthcheck GETs /readyz and returns the process exit code. The image has no shell
// and no curl, so `helm test` and container health checks call this.
func healthcheck(args []string) int {
	url := ""
	if len(args) > 0 {
		url = args[0]
	} else {
		addr := os.Getenv("BULLSHIP_ADDR")
		if addr == "" {
			addr = ":8080"
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if host == "" {
			host = "127.0.0.1"
		}
		url = "http://" + net.JoinHostPort(host, port) + "/readyz"
	}
	res, err := (&http.Client{Timeout: 3 * time.Second}).Get(url)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, url, res.Status)
		return 1
	}
	return 0
}
