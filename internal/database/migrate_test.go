package database

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func rawDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "raw.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

func version(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestMigrateAppliesAllOnFreshDB(t *testing.T) {
	db := rawDB(t)
	var ran []int
	steps := []migration{
		func(tx *sql.Tx) error { ran = append(ran, 0); return nil },
		func(tx *sql.Tx) error { ran = append(ran, 1); return nil },
	}
	if err := runMigrations(db, steps); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ran, []int{0, 1}) || version(t, db) != 2 {
		t.Fatalf("ran=%v version=%d", ran, version(t, db))
	}
	if err := runMigrations(db, steps); err != nil || len(ran) != 2 {
		t.Fatalf("second run re-applied: ran=%v err=%v", ran, err)
	}
}

func TestMigrateStampsExistingM1Database(t *testing.T) {
	db := rawDB(t)
	// M1-era layout: user_version 0, tables present, data inside.
	if _, err := db.Exec(`CREATE TABLE flags(key TEXT PRIMARY KEY, description TEXT, enabled INTEGER, def TEXT, rules TEXT);
		CREATE TABLE environments(key TEXT PRIMARY KEY, name TEXT);
		INSERT INTO flags(key, description) VALUES('keep-me','x');
		INSERT INTO environments VALUES('production','Production')`); err != nil {
		t.Fatal(err)
	}
	step0Ran, step1Ran := false, false
	steps := []migration{
		func(tx *sql.Tx) error { step0Ran = true; _, err := tx.Exec(`DROP TABLE flags`); return err }, // destructive stand-in
		func(tx *sql.Tx) error { step1Ran = true; return nil },
	}
	if err := runMigrations(db, steps); err != nil {
		t.Fatal(err)
	}
	if step0Ran || !step1Ran || version(t, db) != 2 {
		t.Fatalf("step0=%v step1=%v version=%d", step0Ran, step1Ran, version(t, db))
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM flags`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("flags rows = %d, err %v", n, err)
	}
}

func TestMigrateRollsBackOnFailure(t *testing.T) {
	db := rawDB(t)
	steps := []migration{
		func(tx *sql.Tx) error { _, err := tx.Exec(`CREATE TABLE a(x)`); return err },
		func(tx *sql.Tx) error { return errors.New("boom") },
	}
	if err := runMigrations(db, steps); err == nil {
		t.Fatal("want error")
	}
	var n int
	db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='a'`).Scan(&n)
	if n != 0 || version(t, db) != 0 {
		t.Fatalf("table a exists=%d version=%d, want 0/0", n, version(t, db))
	}
}

func TestMigrateRejectsNewerDatabase(t *testing.T) {
	db := rawDB(t)
	db.Exec(`PRAGMA user_version = 5`)
	err := runMigrations(db, []migration{func(tx *sql.Tx) error { return nil }})
	if err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenDBFreshAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	for range 2 { // second pass: reopen is a no-op
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if v := version(t, db); v != len(migrations) {
			t.Fatalf("version = %d, want %d", v, len(migrations))
		}
		var n int
		db.QueryRow(`SELECT count(*) FROM environments WHERE key='production'`).Scan(&n)
		if n != 1 {
			t.Fatalf("production env rows = %d, want 1", n)
		}
		db.Close()
	}
}

func TestOpenDBUpgradesPreM1Database(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, _ := sql.Open("sqlite", path)
	old.Exec(`CREATE TABLE flags(key TEXT PRIMARY KEY, description TEXT, enabled INTEGER, def TEXT, rules TEXT) WITHOUT ROWID;
		INSERT INTO flags VALUES('f','d',1,'true','[]')`)
	old.Close()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var enabled int
	if err := db.QueryRow(`SELECT enabled FROM flag_env WHERE flag_key='f' AND env_key='production'`).Scan(&enabled); err != nil || enabled != 1 {
		t.Fatalf("seed copy: enabled=%d err=%v", enabled, err)
	}
}

func TestMigration1UpgradesM1Database(t *testing.T) {
	db := rawDB(t)
	if err := runMigrations(db, migrations[:1]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO flags(key, description) VALUES('old','')`); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(db, migrations); err != nil {
		t.Fatal(err)
	}
	if v := version(t, db); v != 21 {
		t.Fatalf("version = %d, want 19", v)
	}
	var p string
	if err := db.QueryRow(`SELECT project FROM flags WHERE key='old'`).Scan(&p); err != nil || p != "default" {
		t.Fatalf("project = %q err %v", p, err)
	}
	var keys []string
	rows, err := db.Query(`SELECT key FROM projects`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		rows.Scan(&k)
		keys = append(keys, k)
	}
	if !reflect.DeepEqual(keys, []string{"default"}) {
		t.Fatalf("projects = %v", keys)
	}
}

func TestMigration3Tables(t *testing.T) {
	db := rawDB(t)
	if err := runMigrations(db, migrations); err != nil {
		t.Fatal(err)
	}
	if v := version(t, db); v != 21 {
		t.Fatalf("version = %d, want 19", v)
	}
	for _, name := range []string{"pipelines", "pipeline_versions", "runs", "run_steps", "releases", "events", "jobs", "segments", "users", "sessions", "service_accounts", "login_events", "settings", "roles", "groups", "group_members", "assignments", "signal_endpoints", "signals", "action_sets", "action_runs", "release_templates", "release_plans", "experiments", "experiment_units", "experiment_values", "experiment_totals", "experiment_pending", "experiment_batches", "experiment_purges", "code_repos", "code_repo_flags", "code_refs", "webhooks"} {
		var n int
		db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
		if n != 1 {
			t.Errorf("table %s missing", name)
		}
	}
}

func TestMigration16KeepsExistingRows(t *testing.T) {
	db := rawDB(t)
	if err := runMigrations(db, migrations[:16]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO flags(key, description) VALUES('kept','text');
		INSERT INTO release_plans(template,project,flag,env,current_idx,state,reason,safeguards,milestones,base,segments,version,tripped,started_by,started_at,milestone_started_at)
		VALUES('gradual','default','kept','production',2,'active','','[]','[]','{}','{}',7,0,3,4,5)`); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(db, migrations); err != nil {
		t.Fatal(err)
	}
	var description, state string
	var version, experiments int
	if err := db.QueryRow(`SELECT f.description,p.state,p.version,(SELECT count(*) FROM experiments) FROM flags f JOIN release_plans p ON p.flag=f.key`).
		Scan(&description, &state, &version, &experiments); err != nil || description != "text" || state != "active" || version != 7 || experiments != 0 {
		t.Fatalf("%q %q %d %d err %v", description, state, version, experiments, err)
	}
}

func TestMigration17KeepsExistingRows(t *testing.T) {
	db := rawDB(t)
	if err := runMigrations(db, migrations[:17]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO flags(key, description) VALUES('kept','text');
		INSERT INTO experiments(key,name,env,flag,rule,unit_attr,control,variants,metrics,salt,state,created_at)
		VALUES('exp','Name','production','kept',0,'userId',1,'[]','[]',x'00','stopped',9)`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := runMigrations(db, migrations); err != nil {
			t.Fatal(err)
		}
	}
	var description, state string
	var created, refs int
	if err := db.QueryRow(`SELECT f.description,e.state,e.created_at,
		(SELECT count(*) FROM code_repos)+(SELECT count(*) FROM code_repo_flags)+(SELECT count(*) FROM code_refs)
		FROM flags f JOIN experiments e ON e.flag=f.key`).Scan(&description, &state, &created, &refs); err != nil ||
		description != "text" || state != "stopped" || created != 9 || refs != 0 || version(t, db) != 21 {
		t.Fatalf("%q %q %d %d err %v", description, state, created, refs, err)
	}
	for _, q := range []string{
		`SELECT repo FROM code_repo_flags WHERE flag='a'`,
		`SELECT repo, path, line FROM code_refs WHERE flag='a'`,
		`SELECT flag FROM code_refs WHERE repo='a'`,
	} {
		var id, parent, unused int
		var plan string
		if err := db.QueryRow(`EXPLAIN QUERY PLAN `+q).Scan(&id, &parent, &unused, &plan); err != nil || !strings.HasPrefix(plan, "SEARCH") {
			t.Errorf("%s: plan %q err %v", q, plan, err)
		}
	}
}

func TestMigration19KeepsExistingRows(t *testing.T) {
	db := rawDB(t)
	if err := runMigrations(db, migrations[:19]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO flags(key,description,project,created_at) VALUES('kept','text','default',9)`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := runMigrations(db, migrations); err != nil {
			t.Fatal(err)
		}
	}
	var description, details string
	var created int
	if err := db.QueryRow(`SELECT description,created_at,owner||purpose||remove_by FROM flags WHERE key='kept'`).
		Scan(&description, &created, &details); err != nil || description != "text" || created != 9 || details != "" {
		t.Fatalf("%q %d %q err %v", description, created, details, err)
	}
}

func TestMigration20MarksProduction(t *testing.T) {
	db := rawDB(t)
	if err := runMigrations(db, migrations[:20]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO environments(key,name) VALUES('live','Live')`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := runMigrations(db, migrations); err != nil {
			t.Fatal(err)
		}
	}
	var marked string
	if err := db.QueryRow(`SELECT group_concat(key) FROM environments WHERE production`).Scan(&marked); err != nil || marked != "production" {
		t.Fatalf("marked %q err %v", marked, err)
	}
}
