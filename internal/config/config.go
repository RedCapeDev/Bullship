package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
)

// DefaultMaxStreams is the stream cap when BULLSHIP_MAX_STREAMS is not set: about
// 40 MiB of streams at most.
const DefaultMaxStreams = 1000

// MinToken is the shortest admin token or static key the server accepts.
const MinToken = 16

type Config struct {
	DBPath      string
	Addr        string
	MetricsAddr string // empty: no metrics listener
	AdminToken  string
	CORSOrigins []string
	LogLevel    slog.Level // zero value is info
	MaxStreams  int        // open streams allowed at one time; 0: no cap. FromEnv gives DefaultMaxStreams
	StaticKeys  string     // BULLSHIP_KEYS; loadStatic reads it

	KubeAPI            string
	KubeTokenFile      string
	StepServiceAccount string
	StepNamespace      string
}

// DBPathFromEnv is BULLSHIP_DB, else bullship.db in the working directory. The
// backup and restore commands need the path and nothing else from the environment.
func DBPathFromEnv() string {
	if p := os.Getenv("BULLSHIP_DB"); p != "" {
		return p
	}
	return "bullship.db"
}

// FromEnv reads BULLSHIP_* and fails on any value the server cannot run with,
// so a bad setting stops the pod at start instead of at the first request.
func FromEnv() (Config, error) {
	c := Config{
		DBPath:      DBPathFromEnv(),
		Addr:        os.Getenv("BULLSHIP_ADDR"),
		MetricsAddr: os.Getenv("BULLSHIP_METRICS_ADDR"),
		AdminToken:  os.Getenv("BULLSHIP_ADMIN_TOKEN"),
		StaticKeys:  os.Getenv("BULLSHIP_KEYS"),

		KubeAPI:            os.Getenv("BULLSHIP_KUBE_API"),
		KubeTokenFile:      os.Getenv("BULLSHIP_KUBE_TOKEN_FILE"),
		StepServiceAccount: os.Getenv("BULLSHIP_STEP_SERVICE_ACCOUNT"),
		StepNamespace:      os.Getenv("BULLSHIP_STEP_NAMESPACE"),
	}
	if c.StepNamespace == "" {
		c.StepNamespace = "default"
	}
	if c.KubeAPI != "" && c.KubeTokenFile == "" {
		return c, errors.New("BULLSHIP_KUBE_API needs BULLSHIP_KUBE_TOKEN_FILE")
	}
	if c.Addr == "" {
		c.Addr = ":8080"
	}
	for _, a := range []string{c.Addr, c.MetricsAddr} {
		if a == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(a); err != nil {
			return c, fmt.Errorf("listen address %q: %w", a, err)
		}
	}
	// A mounted Secret file: unlike an environment variable it does not show in /proc/<pid>/environ.
	if path := os.Getenv("BULLSHIP_ADMIN_TOKEN_FILE"); path != "" {
		if c.AdminToken != "" {
			return c, errors.New("set BULLSHIP_ADMIN_TOKEN or BULLSHIP_ADMIN_TOKEN_FILE, not both")
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return c, fmt.Errorf("BULLSHIP_ADMIN_TOKEN_FILE: %w", err)
		}
		if c.AdminToken = strings.TrimSpace(string(b)); c.AdminToken == "" {
			return c, fmt.Errorf("BULLSHIP_ADMIN_TOKEN_FILE %s is empty", path)
		}
	}
	if c.AdminToken != "" && len(c.AdminToken) < MinToken {
		return c, fmt.Errorf("admin token is shorter than %d characters; generate one with: openssl rand -hex 32", MinToken)
	}
	if v := os.Getenv("BULLSHIP_LOG_LEVEL"); v != "" {
		if err := c.LogLevel.UnmarshalText([]byte(v)); err != nil {
			return c, fmt.Errorf("BULLSHIP_LOG_LEVEL: %w", err)
		}
	}
	// A stream costs about 40 KiB, and a client key is public: without a cap, anyone
	// who holds one can fill the memory limit and get the pod killed. So there is a
	// cap unless the operator sets 0.
	c.MaxStreams = DefaultMaxStreams
	if v := os.Getenv("BULLSHIP_MAX_STREAMS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return c, fmt.Errorf("BULLSHIP_MAX_STREAMS %q is not a number of streams", v)
		}
		c.MaxStreams = n
	}
	for _, o := range strings.Split(os.Getenv("BULLSHIP_CORS_ORIGINS"), ",") {
		o = strings.TrimSpace(o)
		if o != "" {
			c.CORSOrigins = append(c.CORSOrigins, o)
		}
	}
	return c, nil
}
