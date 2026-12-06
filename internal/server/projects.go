package server

import (
	"net/http"

	"github.com/bullship-industries/bullship/internal/store"
)

func (a *App) projectRoutes(mux *http.ServeMux) {
	st := a.store
	admin := a.require()
	mux.Handle("GET /api/projects", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, st.Projects(), nil)
	})))
	mux.Handle("PUT /api/projects/{project}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		p := store.Project{Key: r.PathValue("project"), Name: body.Name, Description: body.Description}
		if p.Name == "" {
			p.Name = p.Key
		}
		if err := st.PutProject(r.Context(), p); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, p, nil)
	})))
	mux.Handle("DELETE /api/projects/{project}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, st.DeleteProject(r.Context(), r.PathValue("project")))
	})))
}
