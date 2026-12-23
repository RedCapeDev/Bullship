package server

import (
	"fmt"
	"net/http"

	"github.com/bullship-industries/bullship/internal/auth"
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
			if err := a.requireVisible(r, project); err != nil {
				reply(w, nil, err)
				return
			}
			if !a.store.HasProject(project) {
				reply(w, nil, fmt.Errorf("%w: project %s", store.ErrNotFound, project))
				return
			}
		}
		p, _ := auth.PrincipalFrom(r.Context())
		flags := a.store.List(project)
		visible := make([]store.FlagView, 0, len(flags))
		for _, flag := range flags {
			if a.authz.CanSeeProject(p, flag.Project) {
				visible = append(visible, flag)
			}
		}
		reply(w, visible, nil)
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
		if oldProject, exists := a.store.FlagProject(d.Key); exists {
			if err := a.authorize(r, auth.PermFlagUpdate, oldProject, ""); err != nil {
				reply(w, nil, err)
				return
			}
			if oldProject != d.Project {
				if err := a.authorize(r, auth.PermFlagCreate, d.Project, ""); err != nil {
					reply(w, nil, err)
					return
				}
			}
		} else if err := a.authorize(r, auth.PermFlagCreate, d.Project, ""); err != nil {
			reply(w, nil, err)
			return
		}
		if err := a.store.PutFlag(r.Context(), d); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, d, nil)
	})))
	mux.Handle("DELETE /api/flags/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if project, exists := a.store.FlagProject(r.PathValue("key")); exists {
			if err := a.authorize(r, auth.PermFlagDelete, project, ""); err != nil {
				reply(w, nil, err)
				return
			}
		}
		reply(w, map[string]bool{"ok": true}, a.store.DeleteFlag(r.Context(), r.PathValue("key")))
	})))
}
