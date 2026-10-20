package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func newTestApp(t *testing.T, opts ...func(*Config)) (*App, *httptest.Server) {
	t.Helper()
	cfg := Config{DBPath: filepath.Join(t.TempDir(), "t.db")}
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

func do(t *testing.T, srv *httptest.Server, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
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

func put(t *testing.T, srv *httptest.Server, path, body string) {
	t.Helper()
	if code, resp := do(t, srv, "PUT", path, body); code < 200 || code > 299 {
		t.Fatalf("PUT %s: %d %s", path, code, resp)
	}
}
