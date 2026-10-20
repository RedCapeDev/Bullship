package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

const testAdminToken = "bs_admin_testtoken0000000000000000"

func newTestApp(t *testing.T, opts ...func(*Config)) (*App, *httptest.Server) {
	t.Helper()
	cfg := Config{DBPath: filepath.Join(t.TempDir(), "t.db"), AdminToken: testAdminToken}
	for _, o := range opts {
		o(&cfg)
	}
	app, err := newApp(cfg)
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
