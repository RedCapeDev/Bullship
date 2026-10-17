package main

import (
	"database/sql"
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os"
	"sort"
	"sync"

	_ "modernc.org/sqlite"
)

//go:embed all:web/dist
var webFS embed.FS

const schema = `CREATE TABLE IF NOT EXISTS flags (
	key         TEXT PRIMARY KEY,
	description TEXT NOT NULL DEFAULT '',
	enabled     INTEGER NOT NULL DEFAULT 0,
	def         TEXT NOT NULL DEFAULT 'false',
	rules       TEXT NOT NULL DEFAULT '[]'
) WITHOUT ROWID`

// Store keeps all flags in memory (read path never touches SQLite);
// SQLite is the durable write-through copy.
// ponytail: whole dataset in RAM; fine for thousands of flags, add LRU/paging beyond that.
type Store struct {
	db    *sql.DB
	mu    sync.RWMutex
	flags map[string]Flag
}

func newStore(db *sql.DB) (*Store, error) {
	s := &Store{db: db, flags: map[string]Flag{}}
	rows, err := db.Query(`SELECT key, description, enabled, def, rules FROM flags`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f Flag
		var def, rules string
		if err := rows.Scan(&f.Key, &f.Description, &f.Enabled, &def, &rules); err != nil {
			return nil, err
		}
		f.Default = json.RawMessage(def)
		if err := json.Unmarshal([]byte(rules), &f.Rules); err != nil {
			return nil, err
		}
		s.flags[f.Key] = f
	}
	return s, rows.Err()
}

func (s *Store) Get(key string) (Flag, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f, ok := s.flags[key]
	return f, ok
}

func (s *Store) List() []Flag {
	s.mu.RLock()
	out := make([]Flag, 0, len(s.flags))
	for _, f := range s.flags {
		out = append(out, f)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (s *Store) Put(f Flag) error {
	rules, _ := json.Marshal(f.Rules)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO flags(key,description,enabled,def,rules) VALUES(?,?,?,?,?)
		ON CONFLICT(key) DO UPDATE SET description=excluded.description, enabled=excluded.enabled,
		def=excluded.def, rules=excluded.rules`,
		f.Key, f.Description, f.Enabled, string(f.Default), string(rules))
	if err == nil {
		s.flags[f.Key] = f
	}
	return err
}

func (s *Store) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM flags WHERE key=?`, key)
	if err == nil {
		delete(s.flags, key)
	}
	return err
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func main() {
	path := os.Getenv("BULLSHIP_DB")
	if path == "" {
		path = "bullship.db"
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		log.Fatal(err)
	}
	db.SetMaxOpenConns(1) // single writer; reads are served from memory
	if _, err := db.Exec(schema); err != nil {
		log.Fatal(err)
	}
	st, err := newStore(db)
	if err != nil {
		log.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/flags", func(w http.ResponseWriter, r *http.Request) {
		reply(w, st.List(), nil)
	})
	mux.HandleFunc("GET /api/flags/{key}", func(w http.ResponseWriter, r *http.Request) {
		f, ok := st.Get(r.PathValue("key"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		reply(w, f, nil)
	})
	mux.HandleFunc("PUT /api/flags/{key}", func(w http.ResponseWriter, r *http.Request) {
		var f Flag
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&f); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		f.Key = r.PathValue("key")
		if len(f.Default) == 0 {
			f.Default = json.RawMessage(`false`)
		}
		if f.Rules == nil {
			f.Rules = []Rule{}
		}
		reply(w, f, st.Put(f))
	})
	mux.HandleFunc("DELETE /api/flags/{key}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, st.Delete(r.PathValue("key")))
	})
	mux.HandleFunc("POST /api/evaluate/{key}", func(w http.ResponseWriter, r *http.Request) {
		f, ok := st.Get(r.PathValue("key"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		var ctx map[string]any
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&ctx) // empty body = empty context
		v, why := f.Evaluate(ctx)
		reply(w, map[string]any{"key": f.Key, "value": v, "reason": why}, nil)
	})

	// All flags at once: {"key": value, ...} - what an app client fetches on startup.
	mux.HandleFunc("POST /api/evaluate", func(w http.ResponseWriter, r *http.Request) {
		var ctx map[string]any
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&ctx)
		out := map[string]json.RawMessage{}
		for _, f := range st.List() {
			out[f.Key], _ = f.Evaluate(ctx)
		}
		reply(w, out, nil)
	})

	dist, _ := fs.Sub(webFS, "web/dist")
	mux.Handle("/", http.FileServerFS(dist))

	addr := os.Getenv("BULLSHIP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	log.Println("listening on", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
