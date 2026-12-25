package server

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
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
			Move        *bool  `json:"move"`
			store.FlagDetailsPatch
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		d := store.FlagDef{Key: r.PathValue("key"), Description: body.Description, Project: body.Project}
		if d.Project == "" {
			d.Project = "default"
		}
		saved, err := a.putFlag(r, d, body.FlagDetailsPatch, body.Move == nil || *body.Move)
		reply(w, saved, err)
	})))
	mux.Handle("DELETE /api/flags/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		project, exists := a.store.FlagProject(key)
		if exists {
			if err := a.authorizeFlag(r, auth.PermFlagDelete, project, "", key); err != nil {
				reply(w, nil, err)
				return
			}
		}
		err := a.withTx(r.Context(), func(tx *sql.Tx) error {
			if current, ok := a.store.FlagProject(key); ok != exists || current != project {
				return errFlagChanged(key)
			}
			return a.store.DeleteFlagTx(r.Context(), tx, key)
		})
		reply(w, map[string]bool{"ok": true}, err)
	})))
}

func errFlagChanged(key string) error {
	return fmt.Errorf("%w: flag %s was created, moved or deleted at the same time", store.ErrConflict, key)
}

func (a *App) putFlag(r *http.Request, d store.FlagDef, patch store.FlagDetailsPatch, mayMove bool) (store.FlagDef, error) {
	var origin store.FlagOrigin
	err := a.withTx(r.Context(), func(tx *sql.Tx) (err error) {
		origin, err = a.store.FlagOriginTx(r.Context(), tx, d.Key)
		return err
	})
	if err != nil {
		return d, err
	}
	if origin.Live {
		err = a.mayUpdateFlag(r, d, origin.Project)
	} else {
		err = a.mayCreateFlag(r, d, origin.Project)
	}
	if err != nil {
		return d, err
	}
	if origin.Live && origin.Project != d.Project && !mayMove {
		return d, fmt.Errorf("%w: flag %s is in project %s", store.ErrConflict, d.Key, origin.Project)
	}
	err = a.withTx(r.Context(), func(tx *sql.Tx) error {
		current, err := a.store.FlagOriginTx(r.Context(), tx, d.Key)
		if err != nil {
			return err
		}
		if current != origin {
			return errFlagChanged(d.Key)
		}
		d, err = a.store.PatchFlagTx(r.Context(), tx, d, patch)
		return err
	})
	return d, err
}

func (a *App) mayUpdateFlag(r *http.Request, d store.FlagDef, project string) error {
	if err := a.authorizeFlag(r, auth.PermFlagUpdate, project, "", d.Key); err != nil {
		return err
	}
	if project == d.Project {
		return nil
	}
	for _, permission := range []auth.Permission{auth.PermFlagDelete, auth.PermStateWrite} {
		if err := a.authorize(r, permission, project, ""); err != nil {
			return fmt.Errorf("%w: moving flag %s needs flag.delete and state.write for every environment in project %s", auth.ErrForbidden, d.Key, project)
		}
	}
	return a.authorize(r, auth.PermFlagCreate, d.Project, "")
}

func (a *App) mayCreateFlag(r *http.Request, d store.FlagDef, deletedFrom string) error {
	if err := a.authorize(r, auth.PermFlagCreate, d.Project, ""); err != nil {
		return err
	}
	if deletedFrom == d.Project || !a.store.HasProject(deletedFrom) {
		return nil
	}
	err := a.authorize(r, auth.PermStateWrite, deletedFrom, "")
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: flag key %s is not available", store.ErrConflict, d.Key)
	}
	if err != nil {
		return fmt.Errorf("%w: flag %s was deleted from another project; to create it here you need state.write for every environment there", auth.ErrForbidden, d.Key)
	}
	return nil
}
