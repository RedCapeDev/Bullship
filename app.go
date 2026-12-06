package main

import (
	"database/sql"
	"embed"
	"io/fs"
	"net/http"
	"os"
	"time"
)

//go:embed all:web/dist
var webFS embed.FS

type App struct {
	cfg   Config
	db    *sql.DB
	lock  *os.File
	store *Store
	auth  *Auth
	ops   ops
}

func newApp(cfg Config) (*App, error) {
	lock, err := lockDB(cfg.DBPath)
	if err != nil {
		return nil, err
	}
	// Under the lock and before the open: a staged restore replaces the file.
	if err := applyRestore(cfg.DBPath); err != nil {
		lock.Close()
		return nil, err
	}
	db, err := openDB(cfg.DBPath)
	if err != nil {
		lock.Close()
		return nil, err
	}
	st, err := newStore(db)
	if err != nil {
		db.Close()
		lock.Close()
		return nil, err
	}
	st.broker.max = cfg.MaxStreams
	auth, err := newAuth(db, cfg.AdminToken)
	if err != nil {
		db.Close()
		lock.Close()
		return nil, err
	}
	if err := auth.loadStatic(cfg.StaticKeys); err != nil {
		auth.Close()
		db.Close()
		lock.Close()
		return nil, err
	}
	a := &App{cfg: cfg, db: db, lock: lock, store: st, auth: auth}
	a.ops.started = time.Now()
	return a, nil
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
	// Probes sit outside observe: kubelet calls would drown the request counters and the log.
	root := http.NewServeMux()
	a.probeRoutes(root)
	root.Handle("/", a.observe(corsMiddleware(a.cfg.CORSOrigins, mux)))
	return root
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
		err := a.auth.RevokeKey(r.Context(), r.PathValue("id"))
		if err == nil {
			// A stream is authenticated only when it opens. End them all, so the
			// revoked key cannot keep one; the others reconnect.
			a.store.broker.Kick()
		}
		reply(w, map[string]bool{"ok": true}, err)
	})))
}

func (a *App) Close() error {
	if a.auth != nil {
		a.auth.Close()
	}
	err := a.db.Close() // the last connection closing checkpoints the WAL
	a.lock.Close()
	return err
}
