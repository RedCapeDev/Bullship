package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"

	"github.com/redcapedev/bullship/eval"
)

type SegmentDef struct {
	Key         string           `json:"key"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Project     string           `json:"project"`
	Conditions  []eval.Condition `json:"conditions"`
}

type SegmentUse struct {
	Flag string `json:"flag"`
	Env  string `json:"env"`
	Rule int    `json:"rule"`
}

func (s *Store) Segments() []SegmentDef {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SegmentDef, 0, len(s.segments))
	for _, d := range s.segments {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (s *Store) Segment(key string) (SegmentDef, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.segments[key]
	return d, ok
}

func (s *Store) SegmentProject(key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.segments[key]
	return d.Project, ok
}

func (s *Store) validateRuleSegments(project string, rules []eval.Rule) error {
	for _, rule := range rules {
		for _, key := range rule.Segments {
			d, ok := s.segments[key]
			if !ok {
				return fmt.Errorf("%w: unknown segment %s", ErrInvalid, key)
			}
			if d.Project != "" && d.Project != project {
				return fmt.Errorf("%w: segment %s is not in project %s", ErrInvalid, key, project)
			}
		}
	}
	return nil
}

func (s *Store) PutSegment(ctx context.Context, d SegmentDef) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		return s.PutSegmentTx(ctx, tx, d)
	})
}

func (s *Store) PutSegmentTx(ctx context.Context, tx *sql.Tx, d SegmentDef) error {
	if !ValidKey(d.Key) {
		return fmt.Errorf("%w: segment key %q", ErrInvalid, d.Key)
	}
	if len(d.Conditions) == 0 {
		return fmt.Errorf("%w: segment %s requires at least one condition", ErrInvalid, d.Key)
	}
	if err := eval.CheckNewConditions(d.Conditions, s.segments[d.Key].Conditions); err != nil {
		return fmt.Errorf("%w: segment %s: %v", ErrInvalid, d.Key, err)
	}
	if d.Project != "" {
		if _, ok := s.projects[d.Project]; !ok {
			return fmt.Errorf("%w: unknown project %s", ErrInvalid, d.Project)
		}
	}
	if old, ok := s.segments[d.Key]; ok && d.Project != old.Project {
		for _, use := range s.SegmentUsage(d.Key) {
			fd, ok := s.defs[use.Flag]
			if ok && fd.Project != d.Project {
				return s.segmentInUse(use, old)
			}
		}
	}
	if old, ok := s.segments[d.Key]; ok && !reflect.DeepEqual(old.Conditions, d.Conditions) {
		for _, use := range s.SegmentUsage(d.Key) {
			if e := s.runningExperiment(use.Env, use.Flag); e != nil {
				if s.hiddenFromSegment(use, old) {
					return s.segmentInUse(use, old)
				}
				return experimentLocked(e, "segment "+d.Key+" cannot change")
			}
			if s.crProtected(s.defs[use.Flag].Project, use.Env) {
				if s.hiddenFromSegment(use, old) {
					return s.segmentInUse(use, old)
				}
				return fmt.Errorf("%w: segment %s is used by %s in %s, which requires change requests; create a new segment and switch the flag to it", ErrConflict, d.Key, use.Flag, use.Env)
			}
		}
	}
	conditions, err := json.Marshal(d.Conditions)
	if err != nil {
		return fmt.Errorf("%w: conditions: %v", ErrInvalid, err)
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM segments WHERE key=?`, d.Key).Scan(&count); err != nil {
		return err
	}
	var before json.RawMessage
	if count > 0 {
		var old SegmentDef
		var oldConditions string
		if err := tx.QueryRowContext(ctx, `SELECT key,name,description,project,conditions FROM segments WHERE key=?`, d.Key).
			Scan(&old.Key, &old.Name, &old.Description, &old.Project, &oldConditions); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(oldConditions), &old.Conditions); err != nil {
			return err
		}
		encoded, err := json.Marshal(old)
		if err != nil {
			return err
		}
		before = encoded
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO segments(key,name,description,project,conditions) VALUES(?,?,?,?,?)
		ON CONFLICT(key) DO UPDATE SET name=excluded.name, description=excluded.description, project=excluded.project, conditions=excluded.conditions`,
		d.Key, d.Name, d.Description, d.Project, string(conditions))
	if err != nil {
		return err
	}
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	typ := "segment.updated"
	if count == 0 {
		typ = "segment.created"
	}
	if err := recordEvent(ctx, tx, Event{Type: typ, Project: d.Project, Target: d.Key, Before: before, Data: data}); err != nil {
		return err
	}
	s.deferAfterCommit(tx, func() {
		s.mu.Lock()
		s.segments[d.Key] = d
		s.rebuildAll()
		s.mu.Unlock()
		s.Broker.PublishAll()
	})
	return nil
}

func (s *Store) DeleteSegment(ctx context.Context, key string) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		return s.DeleteSegmentTx(ctx, tx, key)
	})
}

func (s *Store) DeleteSegmentTx(ctx context.Context, tx *sql.Tx, key string) error {
	if !ValidKey(key) {
		return fmt.Errorf("%w: segment key %q", ErrInvalid, key)
	}
	segment, ok := s.segments[key]
	if !ok {
		return fmt.Errorf("%w: segment %s", ErrNotFound, key)
	}
	if uses := s.SegmentUsage(key); len(uses) != 0 {
		return s.segmentInUse(uses[0], segment)
	}
	var before SegmentDef
	var conditions string
	if err := tx.QueryRowContext(ctx, `SELECT key,name,description,project,conditions FROM segments WHERE key=?`, key).
		Scan(&before.Key, &before.Name, &before.Description, &before.Project, &conditions); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(conditions), &before.Conditions); err != nil {
		return err
	}
	beforeJSON, err := json.Marshal(before)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM segments WHERE key=?`, key); err != nil {
		return err
	}
	if err := recordEvent(ctx, tx, Event{Type: "segment.deleted", Project: s.segments[key].Project, Target: key, Before: beforeJSON}); err != nil {
		return err
	}
	s.deferAfterCommit(tx, func() {
		s.mu.Lock()
		delete(s.segments, key)
		s.rebuildAll()
		s.mu.Unlock()
		s.Broker.PublishAll()
	})
	return nil
}

func (s *Store) hiddenFromSegment(use SegmentUse, segment SegmentDef) bool {
	project := s.projects[s.defs[use.Flag].Project]
	return project.Visibility == "private" && project.Key != segment.Project
}

func (s *Store) segmentInUse(use SegmentUse, segment SegmentDef) error {
	if s.hiddenFromSegment(use, segment) {
		return fmt.Errorf("%w: segment %s used by a flag in a private project", ErrConflict, segment.Key)
	}
	return fmt.Errorf("%w: segment %s used by %s@%s#%d", ErrConflict, segment.Key, use.Flag, use.Env, use.Rule)
}

func (s *Store) SegmentUsage(key string) []SegmentUse {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SegmentUse, 0)
	for env, states := range s.state {
		for flag, state := range states {
			for i, rule := range state.Rules {
				for _, segment := range rule.Segments {
					if segment == key {
						out = append(out, SegmentUse{Flag: flag, Env: env, Rule: i})
					}
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Flag != out[j].Flag {
			return out[i].Flag < out[j].Flag
		}
		if out[i].Env != out[j].Env {
			return out[i].Env < out[j].Env
		}
		return out[i].Rule < out[j].Rule
	})
	return out
}
