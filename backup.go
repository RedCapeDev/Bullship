package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
)

// Backup and restore work with `kubectl exec` and `docker exec` on an image that has
// no shell, while the server runs:
//
//	kubectl exec bullship-0 -- /bullship backup - > bullship.db
//	kubectl exec -i bullship-0 -- /bullship restore - < bullship.db
//	kubectl delete pod bullship-0
//
// restore only stages the file. The server applies it at its next start, under the
// same lock that keeps a second server away, because it holds the data in memory and
// cannot swap the file under itself.

func dbPathFromEnv() string {
	if p := os.Getenv("BULLSHIP_DB"); p != "" {
		return p
	}
	return "bullship.db"
}

// backup writes a consistent copy of the database to out ("-" is stdout). It is
// safe while the server runs: VACUUM INTO reads in one transaction, and WAL mode
// lets a reader run beside the writer.
func backup(dbPath, out string) (err error) {
	// sql.Open on a missing file would create an empty database and back that up.
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("no database at %s (set BULLSHIP_DB): %w", dbPath, err)
	}
	dir := filepath.Dir(dbPath) // writable by definition; the root filesystem may not be
	tmp, err := os.CreateTemp(dir, ".bullship-backup-*.db")
	if err != nil {
		return err
	}
	tmp.Close() // VACUUM INTO accepts an empty file
	defer os.Remove(tmp.Name())

	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`VACUUM INTO ?`, tmp.Name()); err != nil {
		return fmt.Errorf("copy the database: %w", err)
	}

	src, err := os.Open(tmp.Name())
	if err != nil {
		return err
	}
	defer src.Close()
	if out == "-" {
		_, err = io.Copy(os.Stdout, src)
		return err
	}
	return writeFileAtomic(out, src)
}

// stageRestore checks the database in in ("-" is stdin) and puts it at <db>.restore,
// where the next start of the server picks it up.
func stageRestore(dbPath, in string) error {
	staged := dbPath + ".restore"
	tmp := staged + ".tmp"
	defer os.Remove(tmp)
	var err error
	if in == "-" {
		err = writeFileAtomic(tmp, os.Stdin)
	} else if _, err = os.Stat(in); err == nil {
		// Through SQLite, not as bytes: a database with a WAL next to it, such as
		// <db>.before-restore after a hard stop, has committed data in both files.
		err = backup(in, tmp)
	}
	if err != nil {
		return err
	}
	if err := checkBackup(tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, staged); err != nil {
		return err
	}
	return syncDir(filepath.Dir(dbPath))
}

// checkBackup refuses a file that is not a sound Bullship database this binary can run.
func checkBackup(path string) error {
	defer os.Remove(path + "-wal") // opening the file may create these two; the
	defer os.Remove(path + "-shm") // copy itself is complete without them
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	var check string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil {
		return fmt.Errorf("not a database: %w", err)
	}
	if check != "ok" {
		return fmt.Errorf("the database is damaged: %s", check)
	}
	var tables, version int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('flags','environments')`).Scan(&tables); err != nil {
		return err
	}
	if tables != 2 {
		return errors.New("not a Bullship database: the flags and environments tables are missing")
	}
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("the backup is from a newer Bullship (schema %d; this binary knows %d)", version, len(migrations))
	}
	return nil
}

// applyRestore swaps a staged restore in. The caller holds the database lock and
// has not opened the database. The file it replaces is kept as <db>.before-restore
// with its WAL; `bullship restore <db>.before-restore` reads both. A start that
// dies halfway leaves a state from which the next start finishes the job.
func applyRestore(dbPath string) error {
	dir, base := filepath.Dir(dbPath), filepath.Base(dbPath)
	// Temporary files of a backup or a restore that died with its container.
	for _, pattern := range []string{".bullship-backup-*", base + ".restore.tmp", "." + base + ".restore.tmp.*"} {
		old, _ := filepath.Glob(filepath.Join(dir, pattern))
		for _, f := range old {
			os.Remove(f)
		}
	}
	staged := dbPath + ".restore"
	if _, err := os.Stat(staged); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	prev := dbPath + ".before-restore"
	if _, err := os.Stat(dbPath); err == nil {
		// The last kept copy goes, and its WAL with it: SQLite would apply that WAL
		// to the copy that takes its place.
		for _, p := range []string{prev + "-wal", prev + "-shm"} {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if err := os.Rename(dbPath, prev); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// After the database: once it is gone, a WAL still here belongs to prev.
	if err := os.Remove(dbPath + "-shm"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(dbPath+"-wal", prev+"-wal"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(staged, dbPath); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(dbPath)); err != nil {
		return err
	}
	slog.Info("restored the database from a backup", "db", dbPath, "previous", prev)
	return nil
}

// writeFileAtomic writes r to path through a temporary file and a rename, so path
// is either the old file or the complete new one.
func writeFileAtomic(path string, r io.Reader) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

// syncDir makes a rename in dir durable.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
