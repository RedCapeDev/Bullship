package main

import (
	"context"
	"database/sql"
)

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

func openDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // single writer; reads are served from memory
	if _, err := db.Exec(ddl); err != nil {
		db.Close()
		return nil, err
	}
	if err := seed(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// seed runs only while environments is empty: creates `production` and copies
// every pre-environment flag state into it.
func seed(db *sql.DB) error {
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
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
	return tx.Commit()
}
