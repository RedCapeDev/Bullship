// Package database owns the SQLite file: the process lock, the schema migrations,
// and backup and restore.
package database

import (
	"database/sql"
	"fmt"
	"os"
	"syscall"

	_ "modernc.org/sqlite" // the driver that sql.Open("sqlite", ...) uses
)

// Lock takes an exclusive advisory lock on <path>.lock for the life of the process.
// Every process keeps its own in-memory copy of the data, so a second server on the
// same file would diverge silently; with the lock it fails at start instead.
// ponytail: unix only (syscall.Flock); add a no-op variant if someone needs a Windows build.
func Lock(path string) (*os.File, error) {
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("database %s is in use by another bullship process: %w", path, err)
	}
	return f, nil
}

// Open opens the database at path and brings its schema up to date.
func Open(path string) (*sql.DB, error) {
	// SQLite would create the file as 0644, and it holds the pipeline definitions,
	// the run logs and the hashes of the API keys. The WAL and the shared-memory
	// file take the mode of this file. A file that exists keeps its mode: the
	// operator may have set it for a volume with a group.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	// synchronous(FULL): a committed write survives power loss. Writes are human-paced, so the fsync cost does not matter.
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)")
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
