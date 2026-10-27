package main

import (
	"fmt"
	"net/http"
)

func (a *App) flagRoutes(mux *http.ServeMux) {
	admin := a.auth.Require()
	mux.Handle("GET /api/flags", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		project := r.URL.Query().Get("project")
		if project != "" {
			if !validKey(project) {
				reply(w, nil, fmt.Errorf("%w: project key %q", ErrInvalid, project))
				return
			}
			if !a.store.hasProject(project) {
				reply(w, nil, fmt.Errorf("%w: project %s", ErrNotFound, project))
				return
			}
		}
		reply(w, a.store.List(project), nil)
	})))
	mux.Handle("PUT /api/flags/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Description string `json:"description"`
			Project     string `json:"project"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		d := FlagDef{Key: r.PathValue("key"), Description: body.Description, Project: body.Project}
		if d.Project == "" {
			d.Project = "default"
		}
		if err := a.store.PutFlag(r.Context(), d); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, d, nil)
	})))
	mux.Handle("DELETE /api/flags/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, a.store.DeleteFlag(r.Context(), r.PathValue("key")))
	})))
}
