package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/redcapedev/bullship/internal/auth"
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

var rootAdminRoutes = []string{
	"GET /api/pipelines", "POST /api/pipelines", "GET /api/pipelines/export",
	"GET /api/pipelines/x", "GET /api/pipelines/x/versions/1", "PUT /api/pipelines/x", "DELETE /api/pipelines/x",
	"POST /api/pipelines/x/plan", "POST /api/pipelines/x/runs",
	"GET /api/runs", "GET /api/runs/x", "GET /api/runs/x/stream", "POST /api/runs/x/cancel",
	"POST /api/runs/x/steps/n/approve", "GET /api/runs/x/steps/n/log",
	"GET /api/releases",
	"GET /api/monitor/status", "GET /api/monitor/pods", "GET /api/monitor/series", "GET /api/monitor/summary",
	"GET /api/signal-endpoints", "PUT /api/signal-endpoints/x", "DELETE /api/signal-endpoints/x", "GET /api/signal-endpoints/x/signals",
	"GET /api/action-sets", "PUT /api/action-sets/x", "DELETE /api/action-sets/x", "GET /api/action-sets/x/runs", "POST /api/action-sets/x/check",
	"PUT /api/release-templates/x", "DELETE /api/release-templates/x",
	"GET /api/webhooks", "GET /api/webhook-events", "PUT /api/webhooks/x", "DELETE /api/webhooks/x", "POST /api/webhooks/x/test",
}

// Every route under /api answers 401 without a token, and the admin routes refuse
// server and client keys. A route added without require shows up here.
func TestEveryAPIRouteRequiresAuth(t *testing.T) {
	_, srv := newTestApp(t)
	server := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	client := mkKey(t, srv, `{"name":"c","type":"client","env":"production"}`)
	adminRoutes := []string{
		"POST /api/auth/password",
		"GET /api/flags", "PUT /api/flags/x", "DELETE /api/flags/x",
		"GET /api/environments", "PUT /api/environments/x", "DELETE /api/environments/x",
		"PUT /api/environments/production/flags/x", "POST /api/environments/production/explain/x", "GET /api/environments/production/flags/x/history",
		"GET /api/projects", "PUT /api/projects/x", "DELETE /api/projects/x",
		"GET /api/api-keys", "POST /api/api-keys", "DELETE /api/api-keys/x",
		"GET /api/service-accounts", "POST /api/service-accounts", "PUT /api/service-accounts/1", "DELETE /api/service-accounts/1", "POST /api/service-accounts/1/keys",
		"GET /api/events",
		"GET /api/code-references", "PUT /api/code-references/x", "DELETE /api/code-references/x", "GET /api/flags/x/code-references",
	}
	adminRoutes = append(adminRoutes, rootAdminRoutes...)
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

func serviceAccountKey(t *testing.T, a *App, role string) (string, int64) {
	t.Helper()
	account, err := a.authz.CreateServiceAccount(t.Context(), "sa-"+role, role)
	mustNil(t, err)
	_, token, err := a.auth.CreateKey(t.Context(), "sa-"+role, auth.KeyAdmin, "", nil, account.ID)
	mustNil(t, err)
	return token, account.ID
}

func TestRootAdminRoutesRefuseOtherRoles(t *testing.T) {
	a, srv := newTestApp(t)
	for _, role := range []string{"viewer", "editor"} {
		key, _ := serviceAccountKey(t, a, role)
		session, _ := sessionToken(t, a, role)
		for _, route := range rootAdminRoutes {
			method, path, _ := strings.Cut(route, " ")
			if code, _ := doAs(t, srv, key, method, path, ""); code != http.StatusForbidden {
				t.Errorf("%s as a %s service account: %d, want 403", route, role, code)
			}
			if code, _ := doSession(t, srv, session, method, path, ""); code != http.StatusForbidden {
				t.Errorf("%s as a %s user: %d, want 403", route, role, code)
			}
		}
	}
	admin, _ := serviceAccountKey(t, a, "admin")
	for _, path := range []string{"/api/pipelines", "/api/runs", "/api/releases", "/api/monitor/status"} {
		if code, body := doAs(t, srv, admin, "GET", path, ""); code != http.StatusOK {
			t.Errorf("GET %s as an admin service account: %d %s", path, code, body)
		}
	}
}

func TestServiceAccountSDKRoutesHidePrivateProjects(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/projects/private", `{"visibility":"private"}`)
	put(t, srv, "/api/flags/secret", `{"project":"private"}`)
	put(t, srv, "/api/flags/public", `{}`)
	put(t, srv, "/api/roles/qa", `{"name":"QA","type":"project","grants":[{"perm":"flag.update"}]}`)
	viewer, viewerID := serviceAccountKey(t, a, "viewer")
	admin, _ := serviceAccountKey(t, a, "admin")

	const env = "/api/environments/production"
	check := func(token string, wantSecret bool) {
		t.Helper()
		for _, route := range []string{"POST /evaluate", "GET /config"} {
			method, path, _ := strings.Cut(route, " ")
			code, body := doAs(t, srv, token, method, env+path, `{}`)
			if code != http.StatusOK || !strings.Contains(body, "public") || strings.Contains(body, "secret") != wantSecret {
				t.Errorf("%s: %d %s, want secret: %v", route, code, body, wantSecret)
			}
		}
		want := http.StatusNotFound
		if wantSecret {
			want = http.StatusOK
		}
		if code, _ := doAs(t, srv, token, "POST", env+"/evaluate/secret", `{}`); code != want {
			t.Errorf("evaluate one flag: %d, want %d", code, want)
		}
	}
	check(viewer, false)
	check(admin, true)

	type stream struct {
		path string
		next func() string
	}
	var streams []stream
	for _, path := range []string{"/stream", "/config/stream"} {
		reader, _ := openSSE(t, srv, env+path, viewer)
		streams = append(streams, stream{path, func() string {
			_, data, err := readEvent(t, reader)
			mustNil(t, err)
			return data
		}})
	}
	expect := func(step string, wantSecret bool) {
		t.Helper()
		for _, s := range streams {
			if data := s.next(); !strings.Contains(data, "public") || strings.Contains(data, "secret") != wantSecret {
				t.Errorf("%s %s: %s, want secret: %v", s.path, step, data, wantSecret)
			}
		}
	}
	expect("before the grant", false)
	put(t, srv, "/api/projects/private/access", fmt.Sprintf(`[{"principal_type":"service_account","principal_id":"%d","role":"qa"}]`, viewerID))
	expect("after the grant", true)
	check(viewer, true)
	put(t, srv, "/api/projects/private/access", `[]`)
	expect("after the grant is removed", false)
	check(viewer, false)
	put(t, srv, "/api/projects/private", `{"visibility":"open"}`)
	expect("after the project is opened", true)
	put(t, srv, "/api/projects/private", `{"visibility":"private"}`)
	expect("after the project is private again", false)
}

func TestServiceAccountWithoutVisibleProjectsGetsNoFlags(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/secret", `{}`)
	put(t, srv, "/api/projects/default", `{"visibility":"private"}`)
	viewer, _ := serviceAccountKey(t, a, "viewer")
	if code, body := doAs(t, srv, viewer, "POST", "/api/environments/production/evaluate", `{}`); code != http.StatusOK || strings.Contains(body, "secret") {
		t.Fatalf("evaluate: %d %s", code, body)
	}
}

func TestRemovedAccessEndsOpenStreams(t *testing.T) {
	a, srv := newTestApp(t)
	key, accountID := serviceAccountKey(t, a, "viewer")
	run := startApprovalRun(t, srv)
	for _, tc := range []struct{ name, method, body string }{
		{"disable", "PUT", `{"disabled":true}`},
		{"demote", "PUT", `{"root_role":"viewer"}`},
		{"password", "PUT", `{"password":"another horse"}`},
		{"delete", "DELETE", ""},
	} {
		user, err := a.authz.CreateUser(t.Context(), tc.name+"@example.test", tc.name, "correct horse", "admin")
		mustNil(t, err)
		if tc.name == "disable" {
			_, err = a.authz.CreateUser(t.Context(), "other@example.test", "other", "correct horse", "admin")
			mustNil(t, err)
		}
		session, err := a.authz.CreateSession(t.Context(), user.ID, "", "")
		mustNil(t, err)
		res := rawReq(t, srv, "GET", "/api/runs/"+run+"/stream", "", map[string]string{"Cookie": sessionCookie + "=" + session})
		t.Cleanup(func() { res.Body.Close() })
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: stream %d", tc.name, res.StatusCode)
		}
		if code, body := do(t, srv, tc.method, fmt.Sprintf("/api/users/%d", user.ID), tc.body); code != http.StatusOK {
			t.Fatalf("%s: %d %s", tc.name, code, body)
		}
		wantStreamEnd(t, tc.name, bufio.NewReader(res.Body))
	}
	for _, tc := range []struct{ method, body string }{{"PUT", `{"root_role":"editor"}`}, {"DELETE", ""}} {
		reader, _ := openSSE(t, srv, "/api/environments/production/config/stream", key)
		if _, _, err := readEvent(t, reader); err != nil {
			t.Fatal(err)
		}
		if code, body := do(t, srv, tc.method, fmt.Sprintf("/api/service-accounts/%d", accountID), tc.body); code != http.StatusOK {
			t.Fatalf("%s the service account: %d %s", tc.method, code, body)
		}
		wantStreamEnd(t, tc.method+" service account", reader)
	}
}

func startApprovalRun(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	p := mkPipeline(t, srv, "gate", approvalGraph)
	code, body := do(t, srv, "POST", "/api/pipelines/"+p.ID+"/runs", `{}`)
	var run struct{ ID string }
	if err := json.Unmarshal([]byte(body), &run); code != http.StatusOK || err != nil {
		t.Fatalf("start the run: %d %s", code, body)
	}
	return run.ID
}

func wantStreamEnd(t *testing.T, name string, reader *bufio.Reader) {
	t.Helper()
	for {
		if _, _, err := readEvent(t, reader); err != nil {
			if !errors.Is(err, io.EOF) {
				t.Fatalf("%s: %v", name, err)
			}
			return
		}
	}
}

func TestCookieWriteOrigin(t *testing.T) {
	a, srv := newTestApp(t)
	session, _ := sessionToken(t, a, "admin")
	host := strings.TrimPrefix(srv.URL, "http://")
	for _, tc := range []struct {
		origin, site string
		refused      bool
	}{
		{"http://" + host, "", false},
		{"https://" + host, "", false},
		{"https://" + host, "same-origin", false},
		{"https://evil.example", "", true},
		{"https://evil.example", "cross-site", true},
		{"http://" + host, "same-site", true},
		{"null", "", true},
	} {
		headers := map[string]string{"Cookie": sessionCookie + "=" + session, "Origin": tc.origin}
		if tc.site != "" {
			headers["Sec-Fetch-Site"] = tc.site
		}
		res := rawReq(t, srv, "DELETE", "/api/groups/none", "", headers)
		res.Body.Close()
		if refused := res.StatusCode == http.StatusForbidden; refused != tc.refused {
			t.Errorf("origin %q, site %q: %d", tc.origin, tc.site, res.StatusCode)
		}
	}
}

func TestSessionCookieIsSecureOverHTTPS(t *testing.T) {
	_, srv := newTestApp(t)
	for proto, want := range map[string]bool{"": false, "http": false, "https": true, "https, http": true} {
		res := rawReq(t, srv, "POST", "/api/auth/logout", "", map[string]string{"X-Forwarded-Proto": proto})
		res.Body.Close()
		if cookies := res.Cookies(); len(cookies) != 1 || cookies[0].Secure != want {
			t.Errorf("X-Forwarded-Proto %q: %v, want Secure %v", proto, cookies, want)
		}
	}
}
