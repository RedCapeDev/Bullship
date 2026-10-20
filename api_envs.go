package main

import "net/http"

func (a *App) envRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/environments", func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.store.Envs(), nil)
	})
	mux.HandleFunc("PUT /api/environments/{env}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		e := Env{Key: r.PathValue("env"), Name: body.Name}
		if e.Name == "" {
			e.Name = e.Key
		}
		if err := a.store.PutEnv(r.Context(), e); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, e, nil)
	})
	mux.HandleFunc("DELETE /api/environments/{env}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, a.store.DeleteEnv(r.Context(), r.PathValue("env")))
	})
}
