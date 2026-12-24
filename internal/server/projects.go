package server

import (
	"net/http"

	"github.com/bullship-industries/bullship/internal/auth"
	"github.com/bullship-industries/bullship/internal/store"
)

func (a *App) projectRoutes(mux *http.ServeMux) {
	st := a.store
	admin := a.require()
	mux.Handle("GET /api/projects", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFrom(r.Context())
		projects := st.Projects()
		visible := make([]store.Project, 0, len(projects))
		for _, project := range projects {
			if a.authz.CanSeeProject(p, project.Key) {
				visible = append(visible, project)
			}
		}
		reply(w, visible, nil)
	})))
	mux.Handle("PUT /api/projects/{project}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name        string  `json:"name"`
			Description string  `json:"description"`
			Visibility  *string `json:"visibility"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		key := r.PathValue("project")
		visibility, exists := a.authz.ProjectVisibility(key)
		if body.Visibility != nil {
			visibility = *body.Visibility
		} else if !exists {
			visibility = "open"
		}
		if err := a.authorize(r, auth.PermProjectManage, key, ""); err != nil {
			reply(w, nil, err)
			return
		}
		p := store.Project{Key: key, Name: body.Name, Description: body.Description, Visibility: visibility}
		if p.Name == "" {
			p.Name = p.Key
		}
		if err := st.PutProject(r.Context(), p); err != nil {
			reply(w, nil, err)
			return
		}
		a.authz.SetProjectVisibility(p.Key, p.Visibility)
		a.store.Broker.PublishAll()
		reply(w, p, nil)
	})))
	mux.Handle("DELETE /api/projects/{project}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("project")
		if err := a.authorize(r, auth.PermProjectManage, project, ""); err != nil {
			reply(w, nil, err)
			return
		}
		err := st.DeleteProject(r.Context(), project)
		if err == nil {
			err = a.authz.DropProject(r.Context(), project)
		}
		reply(w, map[string]bool{"ok": true}, err)
	})))
}
