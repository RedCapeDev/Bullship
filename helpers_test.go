package main

import (
	"net/http/httptest"
	"path/filepath"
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
