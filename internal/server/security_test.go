package server

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/internal/auth"
)

// The UI and the API both carry the browser protections.
func TestSecurityHeaders(t *testing.T) {
	_, srv := newTestApp(t)
	for _, path := range []string{"/", "/api/flags"} {
		res := rawReq(t, srv, "GET", path, testAdminToken, nil)
		res.Body.Close()
		for name, want := range map[string]string{
			"Content-Security-Policy": "frame-ancestors 'none'",
			"X-Content-Type-Options":  "nosniff",
			"X-Frame-Options":         "DENY",
			"Referrer-Policy":         "no-referrer",
		} {
			if got := res.Header.Get(name); !strings.Contains(got, want) {
				t.Errorf("%s: %s = %q, want %q in it", path, name, got, want)
			}
		}
	}
	res := rawReq(t, srv, "GET", "/api/flags", testAdminToken, nil)
	res.Body.Close()
	if got := res.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("API Cache-Control = %q", got)
	}
	if csp := res.Header.Get("Content-Security-Policy"); strings.Contains(strings.SplitN(csp, "style-src", 2)[0], "unsafe-inline") {
		t.Errorf("scripts may run inline: %s", csp)
	}
}

// A change by an admin leaves a line that names the key and not the token. A read does not.
func TestAuditLog(t *testing.T) {
	app, _ := newTestApp(t)
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	call := func(method, path string) {
		req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+testAdminToken)
		app.Handler().ServeHTTP(httptest.NewRecorder(), req)
	}
	call("GET", "/api/flags")
	if strings.Contains(buf.String(), `"msg":"audit"`) {
		t.Fatalf("a read was audited: %s", buf.String())
	}
	call("PUT", "/api/flags/checkout")
	line := buf.String()
	for _, want := range []string{`"msg":"audit"`, `"key_id":"env-token"`, `"route":"PUT /api/flags/{key}"`, `"path":"/api/flags/checkout"`} {
		if !strings.Contains(line, want) {
			t.Errorf("audit line lacks %s: %s", want, line)
		}
	}
	if strings.Contains(line, testAdminToken) {
		t.Fatalf("the token is in the log: %s", line)
	}
	buf.Reset()
	call("PUT", "/api/flags/BAD_KEY") // refused: nothing changed, nothing to audit
	if strings.Contains(buf.String(), `"msg":"audit"`) {
		t.Fatalf("a refused change was audited: %s", buf.String())
	}
}

// A new environment with the key of a deleted one must not bring the old keys back.
func TestDeleteEnvRevokesItsKeys(t *testing.T) {
	app, srv := newTestApp(t)
	put(t, srv, "/api/environments/staging", `{}`)
	stg := mkKey(t, srv, `{"name":"s","type":"client","env":"staging"}`)
	prod := mkKey(t, srv, `{"name":"p","type":"client","env":"production"}`)
	if code, _ := do(t, srv, "DELETE", "/api/environments/staging", ""); code != 200 {
		t.Fatalf("delete: %d", code)
	}
	put(t, srv, "/api/environments/staging", `{}`)
	if code, _ := doAs(t, srv, stg, "POST", "/api/environments/staging/evaluate", `{}`); code != 401 {
		t.Fatalf("the key of the deleted environment: %d, want 401", code)
	}
	if code, _ := doAs(t, srv, prod, "POST", "/api/environments/production/evaluate", `{}`); code != 200 {
		t.Fatalf("the key of another environment: %d, want 200", code)
	}
	// The revocation is in the database, not only in memory.
	var n int
	app.db.QueryRow(`SELECT count(*) FROM api_keys WHERE env='staging' AND revoked_at IS NOT NULL`).Scan(&n)
	if n != 1 {
		t.Fatalf("revoked rows = %d", n)
	}
}

// A route without {env} gives a server or client key nothing to be checked against.
func TestEnvBoundKeyNeedsEnvRoute(t *testing.T) {
	app, srv := newTestApp(t)
	tk := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	h := app.require(auth.KeyServer)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	req := httptest.NewRequest("GET", "/no-env-here", nil)
	req.Header.Set("Authorization", "Bearer "+tk)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", rec.Code)
	}
}

// Every route under /api answers 401 without a token, and the admin routes refuse
// server and client keys. A route added without require shows up here.
func TestEveryAPIRouteRequiresAuth(t *testing.T) {
	_, srv := newTestApp(t)
	server := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	client := mkKey(t, srv, `{"name":"c","type":"client","env":"production"}`)
	adminRoutes := []string{
		"GET /api/flags", "PUT /api/flags/x", "DELETE /api/flags/x",
		"GET /api/environments", "PUT /api/environments/x", "DELETE /api/environments/x",
		"PUT /api/environments/production/flags/x",
		"GET /api/projects", "PUT /api/projects/x", "DELETE /api/projects/x",
		"GET /api/api-keys", "POST /api/api-keys", "DELETE /api/api-keys/x",
		"GET /api/pipelines", "POST /api/pipelines", "GET /api/pipelines/export",
		"GET /api/pipelines/x", "GET /api/pipelines/x/versions/1", "PUT /api/pipelines/x", "DELETE /api/pipelines/x",
		"POST /api/pipelines/x/plan", "POST /api/pipelines/x/runs",
		"GET /api/runs", "GET /api/runs/x", "GET /api/runs/x/stream", "POST /api/runs/x/cancel",
		"POST /api/runs/x/steps/n/approve", "GET /api/runs/x/steps/n/log",
		"GET /api/releases", "GET /api/events",
		"GET /api/monitor/status", "GET /api/monitor/pods", "GET /api/monitor/series", "GET /api/monitor/summary",
	}
	sdkRoutes := []string{
		"POST /api/environments/production/evaluate", "POST /api/environments/production/evaluate/x",
		"GET /api/environments/production/config", "GET /api/environments/production/stream",
		"GET /api/environments/production/config/stream",
	}
	for _, route := range append(append([]string{}, adminRoutes...), sdkRoutes...) {
		method, path, _ := strings.Cut(route, " ")
		if code, _ := doAs(t, srv, "", method, path, ""); code != http.StatusUnauthorized {
			t.Errorf("%s without a token: %d, want 401", route, code)
		}
		if code, _ := doAs(t, srv, "bs_admin_nothere0000000000", method, path, ""); code != http.StatusUnauthorized {
			t.Errorf("%s with an unknown token: %d, want 401", route, code)
		}
	}
	for _, route := range adminRoutes {
		method, path, _ := strings.Cut(route, " ")
		for _, tk := range []string{server, client} {
			if code, _ := doAs(t, srv, tk, method, path, ""); code != http.StatusForbidden {
				t.Errorf("%s with a server or client key: %d, want 403", route, code)
			}
		}
	}
}
