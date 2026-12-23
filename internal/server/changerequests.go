package server

import (
	"context"
	"fmt"
	"net/http"

	"github.com/bullship-industries/bullship/internal/auth"
	"github.com/bullship-industries/bullship/internal/store"
)

type CRSettings = store.CRSettings

func withCRBypass(ctx context.Context) context.Context {
	return store.WithCRBypass(ctx)
}

func (a *App) changeRequestRoutes(mux *http.ServeMux) {
	admin := a.require()
	mux.Handle("GET /api/projects/{project}/environments/{env}/change-requests", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		project, env := r.PathValue("project"), r.PathValue("env")
		if err := a.requireVisible(r, project); err != nil {
			reply(w, nil, err)
			return
		}
		if !a.store.HasProject(project) || !a.store.HasEnv(env) {
			reply(w, nil, fmt.Errorf("%w: project or environment", store.ErrNotFound))
			return
		}
		reply(w, a.store.CRSettings(project, env), nil)
	})))
	mux.Handle("PUT /api/projects/{project}/environments/{env}/change-requests", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		project, env := r.PathValue("project"), r.PathValue("env")
		if err := a.authorize(r, auth.PermProjectManage, project, env); err != nil {
			reply(w, nil, err)
			return
		}
		var setting store.CRSettings
		if err := decode(w, r, &setting); err != nil {
			reply(w, nil, err)
			return
		}
		setting.Project, setting.Env = project, env
		if err := a.store.PutCRSettings(r.Context(), setting); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, a.store.CRSettings(project, env), nil)
	})))
}
