package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/internal/config"
)

const testAdminToken = "bs_admin_testtoken0000000000000000"

func mkKey(t *testing.T, srv *httptest.Server, body string) string {
	t.Helper()
	code, resp := do(t, srv, "POST", "/api/api-keys", body)
	if code != 200 {
		t.Fatalf("mkKey %s: %d %s", body, code, resp)
	}
	var out struct{ Token string }
	if err := json.Unmarshal([]byte(resp), &out); err != nil {
		t.Fatal(err)
	}
	return out.Token
}

func rawReq(t *testing.T, srv *httptest.Server, method, path, token string, hdr map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// openSSE opens a stream. bearer is an optional token for the Authorization header;
// without it the token must be a client key in ?key=.
func openSSE(t *testing.T, srv *httptest.Server, path string, bearer ...string) (*bufio.Reader, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, "GET", srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range bearer {
		req.Header.Set("Authorization", "Bearer "+tk)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); res.Body.Close() })
	return bufio.NewReader(res.Body), cancel
}

func newTestApp(t *testing.T, opts ...func(*config.Config)) (*App, *httptest.Server) {
	t.Helper()
	cfg := config.Config{DBPath: filepath.Join(t.TempDir(), "t.db"), AdminToken: testAdminToken}
	for _, o := range opts {
		o(&cfg)
	}
	app, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Handler())
	t.Cleanup(func() {
		srv.Close()
		app.Close()
	})
	return app, srv
}

func doAs(t *testing.T, srv *httptest.Server, token, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

func do(t *testing.T, srv *httptest.Server, method, path, body string) (int, string) {
	return doAs(t, srv, testAdminToken, method, path, body)
}

func put(t *testing.T, srv *httptest.Server, path, body string) {
	t.Helper()
	if code, resp := do(t, srv, "PUT", path, body); code < 200 || code > 299 {
		t.Fatalf("PUT %s: %d %s", path, code, resp)
	}
}

var bg = context.Background()

func mustNil(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func tmpDB(t *testing.T) string { return filepath.Join(t.TempDir(), "t.db") }
