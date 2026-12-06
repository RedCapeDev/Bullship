package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"sort"
)

// Project is a named group of flags; `default` always exists.
type Project struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// migration1 adds projects and flags.project.
func migration1(tx *sql.Tx) error {
	for _, q := range []string{
		`CREATE TABLE projects(key TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '') WITHOUT ROWID`,
		`INSERT INTO projects VALUES('default','Default','')`,
		`ALTER TABLE flags ADD COLUMN project TEXT NOT NULL DEFAULT 'default'`,
		`CREATE INDEX flags_project ON flags(project)`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) hasProject(key string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.projects[key]
	return ok
}

// Projects returns all projects sorted by key.
func (s *Store) Projects() []Project {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Project, 0, len(s.projects))
	for _, p := range s.projects {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// PutProject creates or updates a project. Empty Name means the key.
func (s *Store) PutProject(ctx context.Context, p Project) error {
	if !validKey(p.Key) {
		return fmt.Errorf("%w: project key %q", ErrInvalid, p.Key)
	}
	if p.Name == "" {
		p.Name = p.Key
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	err := s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(key,name,description) VALUES(?,?,?)
			ON CONFLICT(key) DO UPDATE SET name=excluded.name, description=excluded.description`, p.Key, p.Name, p.Description)
		return err
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.projects[p.Key] = p
	s.mu.Unlock()
	return nil
}

// DeleteProject removes an empty project; `default` cannot be deleted.
func (s *Store) DeleteProject(ctx context.Context, key string) error {
	if !validKey(key) {
		return fmt.Errorf("%w: project key %q", ErrInvalid, key)
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if _, ok := s.projects[key]; !ok {
		return fmt.Errorf("%w: project %s", ErrNotFound, key)
	}
	if key == "default" {
		return fmt.Errorf("%w: the default project cannot be deleted", ErrConflict)
	}
	for _, d := range s.defs {
		if d.Project == key {
			return fmt.Errorf("%w: project %s still has flags", ErrConflict, key)
		}
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE key=?`, key)
		return err
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.projects, key)
	s.mu.Unlock()
	return nil
}

func registerProjectRoutes(mux *http.ServeMux, st *Store, auth *Auth) {
	admin := auth.Require()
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
		p := Project{Key: r.PathValue("project"), Name: body.Name, Description: body.Description}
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
