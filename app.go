package main

import (
	"database/sql"
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:web/dist
var webFS embed.FS

type App struct {
	cfg   Config
	db    *sql.DB
	store *Store
}

func newApp(cfg Config) (*App, error) {
	db, err := openDB(cfg.DBPath)
	if err != nil {
		return nil, err
	}
	st, err := newStore(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &App{cfg: cfg, db: db, store: st}, nil
}

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	a.flagRoutes(mux)
	a.envRoutes(mux)
	registerProjectRoutes(mux, a.store)
	mux.HandleFunc("GET /api/environments/{env}/stream", streamHandler(a.store, streamHeartbeat))
	dist, _ := fs.Sub(webFS, "web/dist")
	mux.Handle("/", http.FileServerFS(dist))
	return mux
}

func (a *App) Close() error { return a.db.Close() }
