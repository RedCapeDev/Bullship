package config

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("BULLSHIP_DB", "")
	t.Setenv("BULLSHIP_ADDR", "")
	t.Setenv("BULLSHIP_OIDC_GROUPS_CLAIM", "")
	if c, err := FromEnv(); err != nil || c.DBPath != "bullship.db" || c.Addr != ":8080" || c.OIDCGroupsClaim != "groups" {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	t.Setenv("BULLSHIP_DB", "/tmp/x.db")
	t.Setenv("BULLSHIP_ADDR", ":9")
	if c, err := FromEnv(); err != nil || c.DBPath != "/tmp/x.db" || c.Addr != ":9" {
		t.Fatalf("env: %+v %v", c, err)
	}
}

func TestConfigOIDCGroupsClaim(t *testing.T) {
	t.Setenv("BULLSHIP_OIDC_GROUPS_CLAIM", "roles")
	c, err := FromEnv()
	if err != nil || c.OIDCGroupsClaim != "roles" {
		t.Fatalf("OIDC groups claim: %+v %v", c, err)
	}
}

func TestConfigFromEnvAuth(t *testing.T) {
	t.Setenv("BULLSHIP_ADMIN_TOKEN", testAdminToken)
	t.Setenv("BULLSHIP_CORS_ORIGINS", " https://a.example, ,https://b.example ")
	c, err := FromEnv()
	if err != nil || c.AdminToken != testAdminToken || !slices.Equal(c.CORSOrigins, []string{"https://a.example", "https://b.example"}) {
		t.Fatalf("%+v %v", c, err)
	}
}

// The admin token can come from a mounted Secret file; a trailing newline is not part of it.
func TestConfigAdminTokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admin-token")
	if err := os.WriteFile(path, []byte(testAdminToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BULLSHIP_ADMIN_TOKEN", "")
	t.Setenv("BULLSHIP_ADMIN_TOKEN_FILE", path)
	if c, err := FromEnv(); err != nil || c.AdminToken != testAdminToken {
		t.Fatalf("%+v %v", c, err)
	}
}

// A setting the server cannot run with must stop it at start.
func TestConfigRejectsBadValues(t *testing.T) {
	for name, env := range map[string][2]string{
		"address without port": {"BULLSHIP_ADDR", "8080"},
		"metrics address":      {"BULLSHIP_METRICS_ADDR", "nope"},
		"short admin token":    {"BULLSHIP_ADMIN_TOKEN", "tok"},
		"missing token file":   {"BULLSHIP_ADMIN_TOKEN_FILE", "/nonexistent/token"},
		"log level":            {"BULLSHIP_LOG_LEVEL", "loud"},
		"stream cap":           {"BULLSHIP_MAX_STREAMS", "-1"},
		"kube api, no token":   {"BULLSHIP_KUBE_API", "https://k8s.example"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(env[0], env[1])
			if c, err := FromEnv(); err == nil {
				t.Fatalf("accepted %s=%s: %+v", env[0], env[1], c)
			}
		})
	}
	t.Setenv("BULLSHIP_ADMIN_TOKEN", testAdminToken)
	t.Setenv("BULLSHIP_ADMIN_TOKEN_FILE", "/nonexistent/token")
	if _, err := FromEnv(); err == nil {
		t.Fatal("accepted both BULLSHIP_ADMIN_TOKEN and BULLSHIP_ADMIN_TOKEN_FILE")
	}
}

// A client key is public, so the stream cap is on unless the operator turns it off.
func TestConfigStreamCapDefault(t *testing.T) {
	t.Setenv("BULLSHIP_ADMIN_TOKEN", testAdminToken)
	if c, err := FromEnv(); err != nil || c.MaxStreams != DefaultMaxStreams {
		t.Fatalf("default: %d %v", c.MaxStreams, err)
	}
	t.Setenv("BULLSHIP_MAX_STREAMS", "0")
	if c, err := FromEnv(); err != nil || c.MaxStreams != 0 {
		t.Fatalf("explicit 0: %d %v", c.MaxStreams, err)
	}
}

func TestConfigKube(t *testing.T) {
	t.Setenv("BULLSHIP_KUBE_API", "")
	if c, err := FromEnv(); err != nil || c.StepNamespace != "default" || c.KubeAPI != "" {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	t.Setenv("BULLSHIP_KUBE_API", "https://k8s.example")
	t.Setenv("BULLSHIP_KUBE_TOKEN_FILE", "/var/token")
	t.Setenv("BULLSHIP_STEP_SERVICE_ACCOUNT", "deployer")
	t.Setenv("BULLSHIP_STEP_NAMESPACE", "apps")
	c, err := FromEnv()
	if err != nil || c.KubeAPI != "https://k8s.example" || c.KubeTokenFile != "/var/token" || c.StepServiceAccount != "deployer" || c.StepNamespace != "apps" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestConfigMonitor(t *testing.T) {
	t.Setenv("BULLSHIP_STEP_NAMESPACE", "apps")
	t.Setenv("BULLSHIP_PROMETHEUS_URL", "")
	t.Setenv("BULLSHIP_MONITOR_NAMESPACES", "")
	if c, err := FromEnv(); err != nil || c.PrometheusURL != "" || !slices.Equal(c.MonitorNamespaces, []string{"apps"}) {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	t.Setenv("BULLSHIP_PROMETHEUS_URL", "http://prometheus.monitoring.svc:9090")
	t.Setenv("BULLSHIP_MONITOR_NAMESPACES", " shop, ,ci ")
	c, err := FromEnv()
	if err != nil || c.PrometheusURL != "http://prometheus.monitoring.svc:9090" || !slices.Equal(c.MonitorNamespaces, []string{"shop", "ci"}) {
		t.Fatalf("%+v %v", c, err)
	}
	t.Setenv("BULLSHIP_MONITOR_NAMESPACES", "shop,ci,shop")
	if c, err := FromEnv(); err != nil || !slices.Equal(c.MonitorNamespaces, []string{"shop", "ci"}) {
		t.Fatalf("duplicates: %+v %v", c, err)
	}
	for _, u := range []string{"ftp://prom", "prom:9090", "http://", "file:///etc/passwd", "http://prom/?a=b", "http://prom/?", "http://prom/#x"} {
		t.Setenv("BULLSHIP_PROMETHEUS_URL", u)
		if _, err := FromEnv(); err == nil {
			t.Fatalf("accepted %q", u)
		}
	}
}

func TestConfigTrustedProxies(t *testing.T) {
	t.Setenv("BULLSHIP_TRUSTED_PROXIES", "10.0.0.0/8, 2001:db8::/32")
	c, err := FromEnv()
	if err != nil || len(c.TrustedProxies) != 2 || !c.TrustedProxies[0].Contains(netip.MustParseAddr("10.1.2.3")) {
		t.Fatalf("trusted proxies: %+v %v", c.TrustedProxies, err)
	}
	t.Setenv("BULLSHIP_TRUSTED_PROXIES", "10.0.0.1")
	if c, err := FromEnv(); err != nil || len(c.TrustedProxies) != 1 {
		t.Fatalf("bare proxy address: %+v %v", c.TrustedProxies, err)
	}
	t.Setenv("BULLSHIP_TRUSTED_PROXIES", "10.0.0.0/33")
	if _, err := FromEnv(); err == nil {
		t.Fatal("accepted an invalid CIDR mask")
	}
}

const testAdminToken = "bs_admin_testtoken0000000000000000"
