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
	auth  *Auth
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
	auth, err := newAuth(db, cfg.AdminToken)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &App{cfg: cfg, db: db, store: st, auth: auth}, nil
}

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	a.flagRoutes(mux)
	a.envRoutes(mux)
	registerProjectRoutes(mux, a.store, a.auth)
	a.apiKeyRoutes(mux)
	sdk := a.auth.Require(KeyServer, KeyClient)
	server := a.auth.Require(KeyServer)
	mux.Handle("GET /api/environments/{env}/stream", sdk(streamHandler(a.store, streamHeartbeat)))
	mux.Handle("GET /api/environments/{env}/config/stream", server(configStreamHandler(a.store, streamHeartbeat)))
	dist, _ := fs.Sub(webFS, "web/dist")
	mux.Handle("/", http.FileServerFS(dist))
	return corsMiddleware(a.cfg.CORSOrigins, mux)
}

func (a *App) apiKeyRoutes(mux *http.ServeMux) {
	admin := a.auth.Require()
	mux.Handle("GET /api/api-keys", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.auth.Keys(), nil)
	})))
	mux.Handle("POST /api/api-keys", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name     string   `json:"name"`
			Type     KeyType  `json:"type"`
			Env      string   `json:"env"`
			Projects []string `json:"projects"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		k, token, err := a.auth.CreateKey(r.Context(), body.Name, body.Type, body.Env, body.Projects)
		if err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, struct {
			Key   APIKey `json:"key"`
			Token string `json:"token"`
		}{k, token}, nil)
	})))
	mux.Handle("DELETE /api/api-keys/{id}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, a.auth.RevokeKey(r.Context(), r.PathValue("id")))
	})))
}

func (a *App) Close() error {
	if a.auth != nil {
		a.auth.Close()
	}
	return a.db.Close()
}
