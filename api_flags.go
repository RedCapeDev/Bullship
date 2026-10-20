package main

import "net/http"

func (a *App) flagRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/flags", func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.store.List(r.URL.Query().Get("project")), nil)
	})
	mux.HandleFunc("PUT /api/flags/{key}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Description string `json:"description"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		d := FlagDef{Key: r.PathValue("key"), Description: body.Description}
		if err := a.store.PutFlag(r.Context(), d); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, d, nil)
	})
	mux.HandleFunc("DELETE /api/flags/{key}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, a.store.DeleteFlag(r.Context(), r.PathValue("key")))
	})
}
