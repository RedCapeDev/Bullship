package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/internal/config"
	"github.com/bullship-industries/bullship/internal/database"
	"github.com/bullship-industries/bullship/internal/store"
)

func tokenFile(t *testing.T, token string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStaticKeys(t *testing.T) {
	const server, client = "static-server-token-0123456789", "static-client-token-0123456789"
	spec := "# name type env token-file [projects]\n\n" +
		"shop server production " + tokenFile(t, server) + "\n" +
		"web client production " + tokenFile(t, client) + " default\n" +
		"later server staging " + tokenFile(t, "static-staging-token-012345") + "\n" // no such environment yet: a warning
	_, srv := newTestApp(t, func(c *config.Config) { c.StaticKeys = spec })

	if code, body := doAs(t, srv, server, "GET", "/api/environments/production/config", ""); code != 200 {
		t.Fatalf("server key: %d %s", code, body)
	}
	if code, body := doAs(t, srv, client, "POST", "/api/environments/production/evaluate", "{}"); code != 200 {
		t.Fatalf("client key: %d %s", code, body)
	}
	if code, _ := doAs(t, srv, client, "GET", "/api/environments/production/config", ""); code != 403 {
		t.Fatalf("a client key read the config: %d", code)
	}
	_, list := do(t, srv, "GET", "/api/api-keys", "")
	if !strings.Contains(list, `"id":"static:shop"`) || !strings.Contains(list, `"static":true`) || !strings.Contains(list, `"projects":["default"]`) {
		t.Fatalf("list: %s", list)
	}
	if code, body := do(t, srv, "DELETE", "/api/api-keys/static:shop", ""); code != 400 || !strings.Contains(body, "BULLSHIP_KEYS") {
		t.Fatalf("revoke a static key: %d %s", code, body)
	}
}

func TestStaticKeysRejectBadSpec(t *testing.T) {
	good := tokenFile(t, "static-server-token-0123456789")
	for name, spec := range map[string]string{
		"too few fields": "shop server production",
		"admin type":     "shop admin production " + good,
		"bad name":       "Shop! server production " + good,
		"bad project":    "shop server production " + good + " Not*Valid",
		"missing file":   "shop server production /nonexistent/token",
		"short token":    "shop server production " + tokenFile(t, "short"),
		"admin token":    "shop server production " + tokenFile(t, testAdminToken),
		"name twice":     "shop server production " + good + "\nshop client production " + tokenFile(t, "another-token-0123456789"),
		"token twice":    "shop server production " + good + "\nweb client production " + good,
	} {
		t.Run(name, func(t *testing.T) {
			app, err := New(config.Config{DBPath: filepath.Join(t.TempDir(), "t.db"), AdminToken: testAdminToken, StaticKeys: spec})
			if err == nil {
				app.Close()
				t.Fatal("started")
			}
			if !strings.Contains(err.Error(), "BULLSHIP_KEYS line") {
				t.Fatalf("the error does not name the line: %v", err)
			}
		})
	}
}

// The drill: back up while the server runs, restore over other data, restart.
func TestBackupRestore(t *testing.T) {
	app, srv := newTestApp(t)
	put(t, srv, "/api/flags/kept", `{}`)
	put(t, srv, "/api/environments/production/flags/kept", `{"enabled":true,"default":true}`)
	tk := mkKey(t, srv, `{"name":"k","type":"server","env":"production"}`)
	out := filepath.Join(t.TempDir(), "backup.db")
	if err := database.Backup(app.cfg.DBPath, out); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{DBPath: filepath.Join(t.TempDir(), "r.db"), AdminToken: testAdminToken}
	other, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.store.PutFlag(context.Background(), store.FlagDef{Key: "replaced"}); err != nil {
		t.Fatal(err)
	}
	other.Close()

	if err := database.StageRestore(cfg.DBPath, out); err != nil {
		t.Fatal(err)
	}
	restored, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	srv2 := httptest.NewServer(restored.Handler())
	defer srv2.Close()
	if _, body := do(t, srv2, "GET", "/api/flags", ""); !strings.Contains(body, `"key":"kept"`) || !strings.Contains(body, `"enabled":true`) || strings.Contains(body, "replaced") {
		t.Fatalf("flags after the restore: %s", body)
	}
	if code, _ := doAs(t, srv2, tk, "GET", "/api/environments/production/config", ""); code != 200 {
		t.Fatalf("the API key did not come back: %d", code)
	}
	if _, err := os.Stat(cfg.DBPath + ".before-restore"); err != nil {
		t.Fatalf("the replaced data is not kept: %v", err)
	}
	if _, err := os.Stat(cfg.DBPath + ".restore"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the staged file is still there: %v", err)
	}
}

func TestRestoreRefusesBadFiles(t *testing.T) {
	app, _ := newTestApp(t)
	good := filepath.Join(t.TempDir(), "good.db")
	if err := database.Backup(app.cfg.DBPath, good); err != nil {
		t.Fatal(err)
	}
	newer := filepath.Join(t.TempDir(), "newer.db")
	empty := filepath.Join(t.TempDir(), "empty.db")
	garbage := filepath.Join(t.TempDir(), "garbage.db")
	raw, _ := os.ReadFile(good)
	os.WriteFile(newer, raw, 0o600)
	os.WriteFile(garbage, []byte(strings.Repeat("not a database ", 500)), 0o600)
	for path, stmt := range map[string]string{newer: `PRAGMA user_version = 99`, empty: `CREATE TABLE x (a)`} {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
		db.Close()
	}

	target := filepath.Join(t.TempDir(), "t.db")
	for file, want := range map[string]string{garbage: "not a database", empty: "not a Bullship database", newer: "newer Bullship"} {
		if err := database.StageRestore(target, file); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", filepath.Base(file), err)
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(target)); len(entries) != 0 {
		t.Errorf("a refused restore left files: %v", entries)
	}
	if err := database.Backup(filepath.Join(t.TempDir(), "missing.db"), "-"); err == nil || !strings.Contains(err.Error(), "no database") {
		t.Errorf("backup of a missing database: %v", err)
	}
}

// A start died after it moved the old database and its WAL aside: the next start
// must finish without losing that WAL, and must clear dead temporary files.
func TestApplyRestoreFinishesAHalfDoneStart(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"bullship.db.before-restore":     "old",
		"bullship.db.before-restore-wal": "old wal",
		"bullship.db.restore":            "new",
		".bullship-backup-1.db":          "killed backup",
		"bullship.db.restore.tmp":        "killed restore",
	}
	for name, s := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	litestream := filepath.Join(dir, ".bullship.db-litestream")
	if err := os.Mkdir(litestream, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := database.ApplyRestore(filepath.Join(dir, "bullship.db")); err != nil {
		t.Fatal(err)
	}
	got := func(name string) string { b, _ := os.ReadFile(filepath.Join(dir, name)); return string(b) }
	if got("bullship.db") != "new" || got("bullship.db.before-restore") != "old" || got("bullship.db.before-restore-wal") != "old wal" {
		t.Fatalf("db=%q before=%q before-wal=%q", got("bullship.db"), got("bullship.db.before-restore"), got("bullship.db.before-restore-wal"))
	}
	for _, name := range []string{"bullship.db.restore", ".bullship-backup-1.db", "bullship.db.restore.tmp"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there", name)
		}
	}
	if _, err := os.Stat(litestream); err != nil {
		t.Errorf("the Litestream directory is gone: %v", err)
	}
}

// Restore from a file that has a WAL next to it, as after a hard stop: the data in
// the WAL must come back too.
func TestRestoreReadsTheWAL(t *testing.T) {
	app, srv := newTestApp(t)
	put(t, srv, "/api/flags/in-wal", `{}`)
	killed := filepath.Join(t.TempDir(), "killed.db")
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(app.cfg.DBPath + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(killed+suffix, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Config{DBPath: filepath.Join(t.TempDir(), "r.db"), AdminToken: testAdminToken}
	if err := database.StageRestore(cfg.DBPath, killed); err != nil {
		t.Fatal(err)
	}
	restored, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	srv2 := httptest.NewServer(restored.Handler())
	defer srv2.Close()
	if _, body := do(t, srv2, "GET", "/api/flags", ""); !strings.Contains(body, `"key":"in-wal"`) {
		t.Fatalf("the flag in the WAL did not come back: %s", body)
	}
}
