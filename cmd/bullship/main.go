// Command bullship is the feature flag server and its operator commands:
// version, healthcheck, backup, restore, refs, export, diff and apply.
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

	"github.com/redcapedev/bullship/internal/config"
	"github.com/redcapedev/bullship/internal/database"
	"github.com/redcapedev/bullship/internal/server"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version":
			fmt.Println(buildVersion())
		case "refs":
			os.Exit(refsCommand(os.Args[2:]))
		case "export", "diff", "apply":
			os.Exit(flagFileCommand(os.Args[1], os.Args[2:]))
		case "healthcheck":
			os.Exit(healthcheck(os.Args[2:]))
		case "backup", "restore":
			if len(os.Args) != 3 {
				fmt.Fprintf(os.Stderr, "usage: bullship %s <file | ->\n", os.Args[1])
				os.Exit(2)
			}
			run := database.Backup
			if os.Args[1] == "restore" {
				run = database.StageRestore
			}
			if err := run(config.DBPathFromEnv(), os.Args[2]); err != nil {
				fmt.Fprintf(os.Stderr, "%s: %v\n", os.Args[1], err)
				os.Exit(1)
			}
			if os.Args[1] == "restore" {
				fmt.Fprintln(os.Stderr, "restore: the backup is checked and staged. Restart the server to apply it; the current data is kept as <db>.before-restore.")
			}
		default:
			fmt.Fprintln(os.Stderr, "usage: bullship [version | healthcheck [url] | backup <file | -> | restore <file | -> | refs <options> | export <options> | diff <options> | apply <options>]")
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
	cfg, err := config.FromEnv()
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
	server.Version = buildVersion()
	return server.Serve(ctx, cfg, nil)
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
