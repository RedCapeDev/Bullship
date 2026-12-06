package server

import (
	"fmt"
	"net/http"

	"github.com/bullship-industries/bullship/internal/store"
)

func (a *App) flagRoutes(mux *http.ServeMux) {
	admin := a.require()
	mux.Handle("GET /api/flags", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		project := r.URL.Query().Get("project")
		if project != "" {
			if !store.ValidKey(project) {
				reply(w, nil, fmt.Errorf("%w: project key %q", store.ErrInvalid, project))
				return
			}
			if !a.store.HasProject(project) {
				reply(w, nil, fmt.Errorf("%w: project %s", store.ErrNotFound, project))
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
		d := store.FlagDef{Key: r.PathValue("key"), Description: body.Description, Project: body.Project}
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
