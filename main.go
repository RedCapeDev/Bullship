package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

// shutdownTimeout is how long in-flight requests get to finish. Keep it below the
// pod's terminationGracePeriodSeconds (30 s by default).
const shutdownTimeout = 10 * time.Second

const maxHeaderBytes = 32 << 10

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version":
			fmt.Println(buildVersion())
		case "healthcheck":
			os.Exit(healthcheck(os.Args[2:]))
		case "backup", "restore":
			if len(os.Args) != 3 {
				fmt.Fprintf(os.Stderr, "usage: bullship %s <file | ->\n", os.Args[1])
				os.Exit(2)
			}
			run := backup
			if os.Args[1] == "restore" {
				run = stageRestore
			}
			if err := run(dbPathFromEnv(), os.Args[2]); err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", os.Args[1], err)
				os.Exit(1)
			}
			if os.Args[1] == "restore" {
				fmt.Fprintln(os.Stderr, "restore: the backup is checked and staged. Restart the server to apply it; the current data is kept as <db>.before-restore.")
			}
		default:
			fmt.Fprintln(os.Stderr, "usage: bullship [version | healthcheck [url] | backup <file | -> | restore <file | ->]")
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
	if n, ok := cgroupMemoryLimit("/sys/fs/cgroup/memory.max"); ok && os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(n / 10 * 8)
		slog.Info("go memory limit set from the container limit", "container_bytes", n, "go_bytes", n/10*8)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	return serve(ctx, cfg, nil)
}

// cgroupMemoryLimit reads the container's memory limit in bytes. ok is false when
// there is no limit ("max") or no cgroup v2 file, as on a laptop.
//
// run gives 80 % of it to the Go runtime as its soft limit. Without that the
// collector lets the heap grow to twice the live data, and the kernel can kill a
// pod whose live data fits well inside the limit. The other 20 % is for memory
// the runtime does not count, such as kernel socket buffers.
// ponytail: cgroup v2 only; on a cgroup v1 node set GOMEMLIMIT by hand.
func cgroupMemoryLimit(path string) (bytes int64, ok bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	return n, err == nil && n > 0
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
