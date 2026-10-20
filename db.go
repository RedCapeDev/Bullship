package main

import "database/sql"

func openDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // single writer; reads are served from memory
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
