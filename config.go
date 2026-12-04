package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
)

const minAdminToken = 16

type Config struct {
	DBPath      string
	Addr        string
	MetricsAddr string // empty: no metrics listener
	AdminToken  string
	CORSOrigins []string
	LogLevel    slog.Level // zero value is info
}

// configFromEnv reads BULLSHIP_* and fails on any value the server cannot run with,
// so a bad setting stops the pod at start instead of at the first request.
func configFromEnv() (Config, error) {
	c := Config{
		DBPath:      os.Getenv("BULLSHIP_DB"),
		Addr:        os.Getenv("BULLSHIP_ADDR"),
		MetricsAddr: os.Getenv("BULLSHIP_METRICS_ADDR"),
		AdminToken:  os.Getenv("BULLSHIP_ADMIN_TOKEN"),
	}
	if c.DBPath == "" {
		c.DBPath = "bullship.db"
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
	if c.AdminToken != "" && len(c.AdminToken) < minAdminToken {
		return c, fmt.Errorf("admin token is shorter than %d characters; generate one with: openssl rand -hex 32", minAdminToken)
	}
	if v := os.Getenv("BULLSHIP_LOG_LEVEL"); v != "" {
		if err := c.LogLevel.UnmarshalText([]byte(v)); err != nil {
			return c, fmt.Errorf("BULLSHIP_LOG_LEVEL: %w", err)
		}
	}
	for _, o := range strings.Split(os.Getenv("BULLSHIP_CORS_ORIGINS"), ",") {
		o = strings.TrimSpace(o)
		if o != "" {
			c.CORSOrigins = append(c.CORSOrigins, o)
		}
	}
	return c, nil
}
