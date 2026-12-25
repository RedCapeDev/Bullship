package server

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
)

func (a *App) rbacRoutes(mux *http.ServeMux) {
	admin := a.require()
	mux.Handle("GET /api/roles", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.authz.Roles(), nil)
	})))
	mux.Handle("PUT /api/roles/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermUserManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		var role auth.Role
		if err := decode(w, r, &role); err != nil {
			reply(w, nil, err)
			return
		}
		role.Key = r.PathValue("key")
		if err := a.authz.PutRole(r.Context(), role); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, role, nil)
	})))
	mux.Handle("DELETE /api/roles/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermUserManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		key := r.PathValue("key")
		if !store.ValidKey(key) {
			reply(w, nil, fmt.Errorf("%w: role key %q", store.ErrInvalid, key))
			return
		}
		reply(w, map[string]bool{"ok": true}, a.authz.DeleteRole(r.Context(), key))
	})))
	mux.Handle("GET /api/groups", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.authz.Groups(), nil)
	})))
	mux.Handle("PUT /api/groups/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermUserManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		var group auth.Group
		if err := decode(w, r, &group); err != nil {
			reply(w, nil, err)
			return
		}
		group.Key = r.PathValue("key")
		if err := a.authz.PutGroup(r.Context(), group); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, group, nil)
	})))
	mux.Handle("DELETE /api/groups/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := a.authorize(r, auth.PermUserManage, "", ""); err != nil {
			reply(w, nil, err)
			return
		}
		key := r.PathValue("key")
		if !store.ValidKey(key) {
			reply(w, nil, fmt.Errorf("%w: group key %q", store.ErrInvalid, key))
			return
		}
		reply(w, map[string]bool{"ok": true}, a.authz.DeleteGroup(r.Context(), key))
	})))
	mux.Handle("GET /api/projects/{project}/access", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("project")
		if err := a.requireVisible(r, project); err != nil {
			reply(w, nil, err)
			return
		}
		if !a.store.HasProject(project) {
			reply(w, nil, fmt.Errorf("%w: project %s", store.ErrNotFound, project))
			return
		}
		reply(w, a.authz.Assignments(project), nil)
	})))
	mux.Handle("PUT /api/projects/{project}/access", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("project")
		if err := a.authorize(r, auth.PermProjectManage, project, ""); err != nil {
			reply(w, nil, err)
			return
		}
		var assignments []auth.Assignment
		if err := decode(w, r, &assignments); err != nil {
			reply(w, nil, err)
			return
		}
		if assignments == nil {
			assignments = []auth.Assignment{}
		}
		if err := a.authz.SetAssignments(r.Context(), project, assignments); err != nil {
			reply(w, nil, err)
			return
		}
		a.store.Broker.PublishAll()
		reply(w, a.authz.Assignments(project), nil)
	})))
}

func (a *App) authorize(r *http.Request, permission auth.Permission, project, env string) error {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return auth.ErrUnauthorized
	}
	return a.authz.Authorize(principal, permission, project, env)
}

func (a *App) authorizeFlag(r *http.Request, permission auth.Permission, project, env, flag string) error {
	err := a.authorize(r, permission, project, env)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: flag %s", store.ErrNotFound, flag)
	}
	return err
}

func (a *App) requireVisible(r *http.Request, project string) error {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return auth.ErrUnauthorized
	}
	if !a.authz.CanSeeProject(principal, project) {
		return fmt.Errorf("%w: project %s", store.ErrNotFound, project)
	}
	return nil
}
