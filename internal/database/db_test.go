package database

import (
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func tmpDB(t *testing.T) string { return filepath.Join(t.TempDir(), "t.db") }

func envKeys(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT key FROM environments ORDER BY key`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		rows.Scan(&k)
		out = append(out, k)
	}
	return out
}

func TestOpenDBFreshSeedsProduction(t *testing.T) {
	db, err := Open(tmpDB(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := envKeys(t, db); !reflect.DeepEqual(got, []string{"production"}) {
		t.Fatalf("envs = %v", got)
	}
	var n int
	db.QueryRow(`SELECT count(*) FROM flag_env`).Scan(&n)
	if n != 0 {
		t.Fatalf("flag_env rows = %d", n)
	}
}

func TestOpenDBMigratesOldSchemaIntoProduction(t *testing.T) {
	path := tmpDB(t)
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`CREATE TABLE flags (key TEXT PRIMARY KEY, description TEXT NOT NULL DEFAULT '',
		enabled INTEGER NOT NULL DEFAULT 0, def TEXT NOT NULL DEFAULT 'false', rules TEXT NOT NULL DEFAULT '[]') WITHOUT ROWID;
		INSERT INTO flags VALUES ('a','first',1,'"x"','[{"conditions":[],"value":1}]'), ('b','',0,'false','[]')`)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var en bool
	var def, rules string
	err = db.QueryRow(`SELECT enabled, def, rules FROM flag_env WHERE flag_key='a' AND env_key='production'`).Scan(&en, &def, &rules)
	if err != nil || !en || def != `"x"` || rules != `[{"conditions":[],"value":1}]` {
		t.Fatalf("a: %v %v %q %q", err, en, def, rules)
	}
	var n int
	db.QueryRow(`SELECT count(*) FROM flag_env WHERE env_key='production'`).Scan(&n)
	if n != 2 {
		t.Fatalf("production rows = %d, want 2", n)
	}
}

func TestOpenDBDoesNotReseed(t *testing.T) {
	path := tmpDB(t)
	db, _ := Open(path)
	db.Exec(`INSERT INTO environments(key,name) VALUES('staging','Staging')`)
	db.Exec(`DELETE FROM environments WHERE key='production'`)
	db.Close()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := envKeys(t, db); !reflect.DeepEqual(got, []string{"staging"}) {
		t.Fatalf("envs = %v", got)
	}
}

// The database holds the API-key hashes and the pipeline definitions: a new file is
// readable by its owner only, and so are the WAL files that SQLite adds beside it.
func TestOpenCreatesPrivateFiles(t *testing.T) {
	path := tmpDB(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO environments(key,name) VALUES('staging','Staging')`); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, path + "-wal"} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s has mode %v; group and others must have no access", filepath.Base(p), fi.Mode().Perm())
		}
	}
}
