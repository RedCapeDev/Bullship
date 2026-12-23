package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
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

	AdminEmail       string
	AdminPassword    string
	OIDIssuer        string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCRedirectURL  string
	OIDCGroupsClaim  string

	KubeAPI            string
	KubeTokenFile      string
	StepServiceAccount string
	StepNamespace      string

	PrometheusURL     string
	MonitorNamespaces []string
	TrustedProxies    []netip.Prefix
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
		DBPath:           DBPathFromEnv(),
		Addr:             os.Getenv("BULLSHIP_ADDR"),
		MetricsAddr:      os.Getenv("BULLSHIP_METRICS_ADDR"),
		AdminToken:       os.Getenv("BULLSHIP_ADMIN_TOKEN"),
		StaticKeys:       os.Getenv("BULLSHIP_KEYS"),
		AdminEmail:       os.Getenv("BULLSHIP_ADMIN_EMAIL"),
		AdminPassword:    os.Getenv("BULLSHIP_ADMIN_PASSWORD"),
		OIDIssuer:        os.Getenv("BULLSHIP_OIDC_ISSUER"),
		OIDCClientID:     os.Getenv("BULLSHIP_OIDC_CLIENT_ID"),
		OIDCClientSecret: os.Getenv("BULLSHIP_OIDC_CLIENT_SECRET"),
		OIDCRedirectURL:  os.Getenv("BULLSHIP_OIDC_REDIRECT_URL"),
		OIDCGroupsClaim:  os.Getenv("BULLSHIP_OIDC_GROUPS_CLAIM"),

		KubeAPI:            os.Getenv("BULLSHIP_KUBE_API"),
		KubeTokenFile:      os.Getenv("BULLSHIP_KUBE_TOKEN_FILE"),
		StepServiceAccount: os.Getenv("BULLSHIP_STEP_SERVICE_ACCOUNT"),
		StepNamespace:      os.Getenv("BULLSHIP_STEP_NAMESPACE"),

		PrometheusURL: os.Getenv("BULLSHIP_PROMETHEUS_URL"),
	}
	if c.StepNamespace == "" {
		c.StepNamespace = "default"
	}
	if c.OIDCGroupsClaim == "" {
		c.OIDCGroupsClaim = "groups"
	}
	if c.PrometheusURL != "" {
		u, err := url.Parse(c.PrometheusURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return c, fmt.Errorf("BULLSHIP_PROMETHEUS_URL %q is not an http or https base URL without a query or fragment", c.PrometheusURL)
		}
	}
	c.MonitorNamespaces = splitList(os.Getenv("BULLSHIP_MONITOR_NAMESPACES"))
	if len(c.MonitorNamespaces) == 0 {
		c.MonitorNamespaces = []string{c.StepNamespace}
	}
	trustedProxies, err := parsePrefixes(os.Getenv("BULLSHIP_TRUSTED_PROXIES"))
	if err != nil {
		return c, fmt.Errorf("BULLSHIP_TRUSTED_PROXIES: %w", err)
	}
	c.TrustedProxies = trustedProxies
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
	c.CORSOrigins = splitList(os.Getenv("BULLSHIP_CORS_ORIGINS"))
	if (c.AdminEmail == "") != (c.AdminPassword == "") {
		return c, errors.New("BULLSHIP_ADMIN_EMAIL and BULLSHIP_ADMIN_PASSWORD must be set together")
	}
	oidcValues := []string{c.OIDIssuer, c.OIDCClientID, c.OIDCClientSecret, c.OIDCRedirectURL}
	set := 0
	for _, v := range oidcValues {
		if v != "" {
			set++
		}
	}
	if set != 0 && set != 4 {
		return c, errors.New("all BULLSHIP_OIDC_* variables must be set together")
	}
	if c.OIDCRedirectURL != "" {
		u, err := url.Parse(c.OIDCRedirectURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return c, fmt.Errorf("BULLSHIP_OIDC_REDIRECT_URL %q is not an absolute URL", c.OIDCRedirectURL)
		}
	}
	return c, nil
}

func splitList(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func parsePrefixes(value string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, entry := range strings.Split(value, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(entry); err == nil {
			prefix = prefix.Masked()
			if !slices.Contains(out, prefix) {
				out = append(out, prefix)
			}
			continue
		}
		addr, err := netip.ParseAddr(entry)
		if err != nil {
			return nil, fmt.Errorf("invalid proxy address or CIDR %q", entry)
		}
		prefix := netip.PrefixFrom(addr, addr.BitLen())
		if !slices.Contains(out, prefix) {
			out = append(out, prefix)
		}
	}
	return out, nil
}
