package database

import (
	"context"
	"database/sql"
	"fmt"
)

// migration is one schema step. Steps are append-only: never edit an element
// once released; PRAGMA user_version records how many have run.
type migration func(tx *sql.Tx) error

var migrations = []migration{migration0, migration1, migration2}

func migrate(db *sql.DB) error { return runMigrations(db, migrations) }

// runMigrations applies every pending step in one transaction.
func runMigrations(db *sql.DB, steps []migration) error {
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var v int
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v > len(steps) {
		return fmt.Errorf("database schema version %d is newer than this binary (%d)", v, len(steps))
	}
	if v == 0 {
		legacy, err := legacyM1(tx)
		if err != nil {
			return err
		}
		if legacy {
			v = 1 // M1 database: step 0 already happened
		}
	}
	for i := v; i < len(steps); i++ {
		if err := steps[i](tx); err != nil {
			return fmt.Errorf("migration %d: %w", i, err)
		}
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", len(steps))); err != nil {
		return err
	}
	return tx.Commit()
}

// legacyM1 reports a database created by M1 (before user_version was used).
func legacyM1(tx *sql.Tx) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('flags','environments')`).Scan(&n)
	return n == 2, err
}

// flags.enabled/def/rules are legacy columns (pre-environments): kept, read only by the seed.
const ddl = `
CREATE TABLE IF NOT EXISTS flags (
	key         TEXT PRIMARY KEY,
	description TEXT NOT NULL DEFAULT '',
	enabled     INTEGER NOT NULL DEFAULT 0,
	def         TEXT NOT NULL DEFAULT 'false',
	rules       TEXT NOT NULL DEFAULT '[]'
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS environments (
	key  TEXT PRIMARY KEY,
	name TEXT NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS flag_env (
	flag_key TEXT NOT NULL,
	env_key  TEXT NOT NULL,
	enabled  INTEGER NOT NULL DEFAULT 0,
	def      TEXT NOT NULL DEFAULT 'false',
	rules    TEXT NOT NULL DEFAULT '[]',
	PRIMARY KEY (flag_key, env_key)
) WITHOUT ROWID;`

// migration1 adds projects and flags.project.
func migration1(tx *sql.Tx) error {
	for _, q := range []string{
		`CREATE TABLE projects(key TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '') WITHOUT ROWID`,
		`INSERT INTO projects VALUES('default','Default','')`,
		`ALTER TABLE flags ADD COLUMN project TEXT NOT NULL DEFAULT 'default'`,
		`CREATE INDEX flags_project ON flags(project)`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

// migration2 adds API keys.
func migration2(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS api_keys (
		id          TEXT PRIMARY KEY,
		name        TEXT NOT NULL,
		type        TEXT NOT NULL,
		env         TEXT NOT NULL DEFAULT '',
		projects    TEXT NOT NULL,
		prefix      TEXT NOT NULL,
		hash        TEXT NOT NULL UNIQUE,
		created_at  INTEGER NOT NULL,
		last_used_at INTEGER,
		revoked_at  INTEGER
	) WITHOUT ROWID`)
	return err
}

// migration0 is the M1 schema plus its one-shot seed: creates `production` and
// copies every pre-environment flag state into it (only while environments is empty).
func migration0(tx *sql.Tx) error {
	if _, err := tx.Exec(ddl); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM environments`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err := tx.Exec(`INSERT INTO environments(key,name) VALUES('production','production')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO flag_env(flag_key,env_key,enabled,def,rules)
			SELECT key,'production',enabled,def,rules FROM flags`); err != nil {
			return err
		}
	}
	return nil
}
