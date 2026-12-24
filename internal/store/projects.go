package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
)

// Project is a named group of flags; `default` always exists.
type Project struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Visibility  string `json:"visibility"`
}

// HasProject reports whether the project exists.
func (s *Store) HasProject(key string) bool {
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
	if !ValidKey(p.Key) {
		return fmt.Errorf("%w: project key %q", ErrInvalid, p.Key)
	}
	if p.Visibility == "" {
		p.Visibility = "open"
	}
	if p.Visibility != "open" && p.Visibility != "protected" && p.Visibility != "private" {
		return fmt.Errorf("%w: project visibility %q", ErrInvalid, p.Visibility)
	}
	if p.Name == "" {
		p.Name = p.Key
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE key=?`, p.Key).Scan(&count); err != nil {
			return err
		}
		var before json.RawMessage
		if count > 0 {
			var old Project
			if err := tx.QueryRowContext(ctx, `SELECT key,name,description,visibility FROM projects WHERE key=?`, p.Key).
				Scan(&old.Key, &old.Name, &old.Description, &old.Visibility); err != nil {
				return err
			}
			encoded, err := json.Marshal(old)
			if err != nil {
				return err
			}
			before = encoded
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO projects(key,name,description,visibility) VALUES(?,?,?,?)
			ON CONFLICT(key) DO UPDATE SET name=excluded.name, description=excluded.description, visibility=excluded.visibility`, p.Key, p.Name, p.Description, p.Visibility)
		if err != nil {
			return err
		}
		data, err := json.Marshal(p)
		if err != nil {
			return err
		}
		typ := "project.updated"
		if count == 0 {
			typ = "project.created"
		}
		return recordEvent(ctx, tx, Event{Type: typ, Project: p.Key, Before: before, Data: data})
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
	if !ValidKey(key) {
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
	for _, d := range s.segments {
		if d.Project == key {
			return fmt.Errorf("%w: project %s still has segments", ErrConflict, key)
		}
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := noOpenChangeRequests(ctx, tx, "project=?", key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM change_requests WHERE project=?`, key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM release_plans WHERE project=?`, key); err != nil {
			return err
		}
		var before Project
		if err := tx.QueryRowContext(ctx, `SELECT key,name,description,visibility FROM projects WHERE key=?`, key).
			Scan(&before.Key, &before.Name, &before.Description, &before.Visibility); err != nil {
			return err
		}
		beforeJSON, err := json.Marshal(before)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE key=?`, key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cr_settings WHERE project=?`, key); err != nil {
			return err
		}
		return recordEvent(ctx, tx, Event{Type: "project.deleted", Project: key, Before: beforeJSON})
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.projects, key)
	for id := range s.crSettings {
		if id[0] == key {
			delete(s.crSettings, id)
		}
	}
	s.mu.Unlock()
	return nil
}
