package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/bullship-industries/bullship/eval"
)

const (
	ExperimentDraft   = "draft"
	ExperimentRunning = "running"
	ExperimentStopped = "stopped"

	MetricConversion = "conversion"
	MetricValue      = "value"

	maxRunningExperiments = 20
	maxExperimentVariants = 10
	maxExperimentMetrics  = 5
	maxExperimentName     = 200
)

type ExperimentMetric struct {
	Key       string `json:"key"`
	Kind      string `json:"kind"`
	Direction string `json:"direction"`
	Primary   bool   `json:"primary"`
}

type Experiment struct {
	Key       string             `json:"key"`
	Name      string             `json:"name"`
	Project   string             `json:"project"`
	Env       string             `json:"env"`
	Flag      string             `json:"flag"`
	Rule      int                `json:"rule"`
	UnitAttr  string             `json:"unit_attr,omitempty"`
	Control   int                `json:"control"`
	Variants  []eval.Variant     `json:"variants,omitempty"`
	Metrics   []ExperimentMetric `json:"metrics"`
	State     string             `json:"state"`
	CreatedAt time.Time          `json:"created_at"`
	StartedAt *time.Time         `json:"started_at,omitempty"`
	StoppedAt *time.Time         `json:"stopped_at,omitempty"`
	Shipped   *int               `json:"shipped,omitempty"`
	Shipping  *int               `json:"shipping,omitempty"`
	ShipCR    *int64             `json:"ship_request,omitempty"`
	id        int64
	salt      []byte
}

func (e *Experiment) marker() *eval.Experiment {
	metrics := make([]string, len(e.Metrics))
	for i, m := range e.Metrics {
		metrics[i] = m.Key
	}
	return &eval.Experiment{Key: e.Key, Rule: e.Rule, UnitAttr: e.UnitAttr, Metrics: metrics}
}

func (e *Experiment) variantFor(unit string) (int, bool) {
	return eval.Flag{Key: e.Flag, Rules: []eval.Rule{{Variants: e.Variants}}}.VariantFor(0, unit)
}

func loadExperiments(db *sql.DB) (map[string]*Experiment, error) {
	rows, err := db.Query(`SELECT id,key,name,env,flag,rule,unit_attr,control,variants,metrics,salt,state,created_at,started_at,stopped_at,shipped,shipping,ship_request FROM experiments`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*Experiment{}
	for rows.Next() {
		var e Experiment
		var variants, metrics string
		var created int64
		var started, stopped sql.NullInt64
		if err := rows.Scan(&e.id, &e.Key, &e.Name, &e.Env, &e.Flag, &e.Rule, &e.UnitAttr, &e.Control, &variants, &metrics, &e.salt,
			&e.State, &created, &started, &stopped, &e.Shipped, &e.Shipping, &e.ShipCR); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(variants), &e.Variants); err != nil {
			return nil, fmt.Errorf("experiment %s variants: %w", e.Key, err)
		}
		if err := json.Unmarshal([]byte(metrics), &e.Metrics); err != nil {
			return nil, fmt.Errorf("experiment %s metrics: %w", e.Key, err)
		}
		e.CreatedAt = time.UnixMilli(created).UTC()
		e.StartedAt, e.StoppedAt = nullableTime(started), nullableTime(stopped)
		out[e.Key] = &e
	}
	return out, rows.Err()
}

func nullableTime(ms sql.NullInt64) *time.Time {
	if !ms.Valid {
		return nil
	}
	t := time.UnixMilli(ms.Int64).UTC()
	return &t
}

func (s *Store) experimentView(e *Experiment) Experiment {
	out := *e
	out.Project = s.defs[e.Flag].Project
	if e.State == ExperimentDraft {
		if st := s.state[e.Env][e.Flag]; e.Rule < len(st.Rules) {
			out.Variants, out.UnitAttr = st.Rules[e.Rule].Variants, st.Rules[e.Rule].UnitAttr()
		}
	}
	return out
}

func (s *Store) Experiments() []Experiment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Experiment, 0, len(s.experiments))
	for _, e := range s.experiments {
		out = append(out, s.experimentView(e))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (s *Store) Experiment(key string) (Experiment, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.experiments[key]
	if !ok {
		return Experiment{}, false
	}
	return s.experimentView(e), true
}

func (s *Store) runningExperiment(env, flag string) *Experiment {
	for _, e := range s.experiments {
		if e.State == ExperimentRunning && e.Env == env && e.Flag == flag {
			return e
		}
	}
	return nil
}

func (s *Store) RunningExperiment(env, flag string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if e := s.runningExperiment(env, flag); e != nil {
		return e.Key, true
	}
	return "", false
}

func experimentLocked(e *Experiment, what string) error {
	return fmt.Errorf("%w: experiment %s is running on %s in %s, so %s; stop the experiment first", ErrConflict, e.Key, e.Flag, e.Env, what)
}

func (s *Store) checkExperimentState(env, flag string, next *State) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e := s.runningExperiment(env, flag)
	if e == nil {
		return nil
	}
	if next == nil {
		return experimentLocked(e, "its state cannot be cleared")
	}
	same, err := sameExperimentRules(s.state[env][flag].Rules, next.Rules, e.Rule)
	if err != nil {
		return err
	}
	if !same {
		return experimentLocked(e, "its rules are locked, except for a higher rollout percent")
	}
	return nil
}

func rolloutPercent(r eval.Rule) float64 {
	if r.Rollout == nil {
		return 100
	}
	return r.Rollout.Percent
}

func sameExperimentRules(current, next []eval.Rule, rule int) (bool, error) {
	if len(current) != len(next) || rule >= len(current) {
		return false, nil
	}
	if current[rule].UnitAttr() != next[rule].UnitAttr() || rolloutPercent(next[rule]) < rolloutPercent(current[rule]) {
		return false, nil
	}
	encoded := [2][]byte{}
	for i, rules := range [][]eval.Rule{current, next} {
		rules = slices.Clone(rules)
		rules[rule].Rollout = nil
		var err error
		if encoded[i], err = json.Marshal(rules); err != nil {
			return false, fmt.Errorf("%w: rules: %v", ErrInvalid, err)
		}
	}
	return string(encoded[0]) == string(encoded[1]), nil
}

func (s *Store) checkNoExperiment(what string, match func(*Experiment) bool) error {
	for _, e := range s.experiments {
		if e.State == ExperimentRunning && match(e) {
			return experimentLocked(e, what)
		}
	}
	return nil
}

func validateExperiment(e *Experiment) error {
	if !ValidKey(e.Key) {
		return fmt.Errorf("%w: experiment key %q", ErrInvalid, e.Key)
	}
	if e.Name == "" {
		e.Name = e.Key
	}
	if len(e.Name) > maxExperimentName {
		return fmt.Errorf("%w: the experiment name is longer than %d bytes", ErrInvalid, maxExperimentName)
	}
	if e.Rule < 0 || e.Control < 0 || e.Control >= maxExperimentVariants {
		return fmt.Errorf("%w: rule and control must be valid positions", ErrInvalid)
	}
	if len(e.Metrics) == 0 || len(e.Metrics) > maxExperimentMetrics {
		return fmt.Errorf("%w: an experiment needs 1 to %d metrics", ErrInvalid, maxExperimentMetrics)
	}
	e.Metrics = slices.Clone(e.Metrics)
	primary := 0
	seen := map[string]bool{}
	for i := range e.Metrics {
		m := &e.Metrics[i]
		if !ValidKey(m.Key) || seen[m.Key] {
			return fmt.Errorf("%w: metric key %q is not valid or repeats", ErrInvalid, m.Key)
		}
		seen[m.Key] = true
		if m.Direction == "" {
			m.Direction = "increase"
		}
		if m.Kind != MetricConversion && m.Kind != MetricValue || m.Direction != "increase" && m.Direction != "decrease" {
			return fmt.Errorf("%w: metric %s needs kind conversion or value and direction increase or decrease", ErrInvalid, m.Key)
		}
		if m.Primary {
			primary++
		}
	}
	if primary == 0 && len(e.Metrics) == 1 {
		e.Metrics[0].Primary, primary = true, 1
	}
	if primary != 1 {
		return fmt.Errorf("%w: exactly one metric must be primary", ErrInvalid)
	}
	return nil
}

func (s *Store) ownedExperiment(key, project string) (*Experiment, error) {
	e, ok := s.experiments[key]
	if !ok || s.defs[e.Flag].Project != project {
		return nil, fmt.Errorf("%w: experiment %s", ErrNotFound, key)
	}
	return e, nil
}

func (s *Store) experimentEvent(ctx context.Context, tx *sql.Tx, typ string, before, after *Experiment) error {
	event := Event{Type: typ}
	for i, e := range []*Experiment{before, after} {
		if e == nil {
			continue
		}
		view := s.experimentView(e)
		data, err := json.Marshal(view)
		if err != nil {
			return err
		}
		if i == 0 {
			event.Before = data
		} else {
			event.Data = data
		}
		event.Project, event.Env, event.Flag, event.Target = view.Project, view.Env, view.Flag, view.Key
	}
	return recordEvent(ctx, tx, event)
}

func (s *Store) keepExperiment(tx *sql.Tx, e *Experiment, served bool) {
	s.deferAfterCommit(tx, func() {
		s.mu.Lock()
		s.experiments[e.Key] = e
		if served {
			s.rebuild(e.Env)
		}
		s.mu.Unlock()
		if served {
			s.Broker.Publish(e.Env)
		}
	})
}

func (s *Store) PutExperiment(ctx context.Context, e Experiment, project, oldProject string) (Experiment, error) {
	if err := validateExperiment(&e); err != nil {
		return Experiment{}, err
	}
	metrics, err := json.Marshal(e.Metrics)
	if err != nil {
		return Experiment{}, err
	}
	err = s.WithTx(ctx, func(tx *sql.Tx) error {
		if d, ok := s.defs[e.Flag]; !ok || d.Project != project {
			return fmt.Errorf("%w: flag %s", ErrNotFound, e.Flag)
		}
		if _, ok := s.envs[e.Env]; !ok {
			return fmt.Errorf("%w: environment %s", ErrNotFound, e.Env)
		}
		next := &Experiment{Key: e.Key, Name: e.Name, Env: e.Env, Flag: e.Flag, Rule: e.Rule, Control: e.Control, Metrics: e.Metrics,
			State: ExperimentDraft, CreatedAt: s.crNow().UTC().Truncate(time.Millisecond)}
		old, exists := s.experiments[e.Key]
		if exists != (oldProject != "") {
			return fmt.Errorf("%w: experiment %s was created or deleted by another request", ErrConflict, e.Key)
		}
		if !exists {
			result, err := tx.ExecContext(ctx, `INSERT INTO experiments(key,name,env,flag,rule,unit_attr,control,variants,metrics,salt,state,created_at)
				VALUES(?,?,?,?,?,'',?,'[]',?,x'',?,?)`, next.Key, next.Name, next.Env, next.Flag, next.Rule, next.Control, string(metrics), next.State, next.CreatedAt.UnixMilli())
			if err != nil {
				return err
			}
			if next.id, err = result.LastInsertId(); err != nil {
				return err
			}
			s.keepExperiment(tx, next, false)
			return s.experimentEvent(ctx, tx, "experiment.created", nil, next)
		}
		if _, err := s.ownedExperiment(e.Key, oldProject); err != nil {
			return err
		}
		if old.State != ExperimentDraft {
			return fmt.Errorf("%w: experiment %s has started, so it can no longer change", ErrConflict, e.Key)
		}
		next.id, next.CreatedAt = old.id, old.CreatedAt
		if _, err := tx.ExecContext(ctx, `UPDATE experiments SET name=?,env=?,flag=?,rule=?,control=?,metrics=? WHERE id=?`,
			next.Name, next.Env, next.Flag, next.Rule, next.Control, string(metrics), next.id); err != nil {
			return err
		}
		s.keepExperiment(tx, next, false)
		return s.experimentEvent(ctx, tx, "experiment.updated", old, next)
	})
	if err != nil {
		return Experiment{}, err
	}
	out, _ := s.Experiment(e.Key)
	return out, nil
}

func (s *Store) StartExperiment(ctx context.Context, key, project string) (Experiment, error) {
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		old, err := s.ownedExperiment(key, project)
		if err != nil {
			return err
		}
		if old.State != ExperimentDraft {
			return fmt.Errorf("%w: experiment %s has already started", ErrConflict, key)
		}
		running := 0
		for _, other := range s.experiments {
			if other.State == ExperimentRunning {
				running++
			}
		}
		if running >= maxRunningExperiments {
			return fmt.Errorf("%w: %d experiments are already running", ErrConflict, running)
		}
		if other := s.runningExperiment(old.Env, old.Flag); other != nil {
			return fmt.Errorf("%w: experiment %s is already running on %s in %s", ErrConflict, other.Key, old.Flag, old.Env)
		}
		var releases int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM release_plans WHERE flag=? AND env=? AND state IN ('active','paused','awaiting_approval')`,
			old.Flag, old.Env).Scan(&releases); err != nil {
			return err
		}
		if releases > 0 {
			return fmt.Errorf("%w: %s has an unfinished release in %s", ErrConflict, old.Flag, old.Env)
		}
		st := s.state[old.Env][old.Flag]
		if !st.Enabled {
			return fmt.Errorf("%w: %s is disabled in %s", ErrConflict, old.Flag, old.Env)
		}
		if old.Rule >= len(st.Rules) {
			return fmt.Errorf("%w: %s has no rule %d in %s", ErrConflict, old.Flag, old.Rule+1, old.Env)
		}
		rule := st.Rules[old.Rule]
		served := 0
		for _, v := range rule.Variants {
			if v.Weight > 0 {
				served++
			}
		}
		if served < 2 || len(rule.Variants) > maxExperimentVariants {
			return fmt.Errorf("%w: rule %d needs 2 to %d variants with a weight above 0", ErrConflict, old.Rule+1, maxExperimentVariants)
		}
		if old.Control >= len(rule.Variants) || rule.Variants[old.Control].Weight == 0 {
			return fmt.Errorf("%w: the control variant must exist and have a weight above 0", ErrConflict)
		}
		next := *old
		now := s.crNow().UTC().Truncate(time.Millisecond)
		next.State, next.StartedAt, next.UnitAttr = ExperimentRunning, &now, rule.UnitAttr()
		next.salt = make([]byte, 32)
		if _, err := rand.Read(next.salt); err != nil {
			return err
		}
		variants, err := json.Marshal(rule.Variants)
		if err != nil {
			return err
		}
		next.Variants = nil
		if err := json.Unmarshal(variants, &next.Variants); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE experiments SET state=?,started_at=?,unit_attr=?,variants=?,salt=? WHERE id=?`,
			next.State, now.UnixMilli(), next.UnitAttr, string(variants), next.salt, next.id); err != nil {
			return err
		}
		s.keepExperiment(tx, &next, true)
		return s.experimentEvent(ctx, tx, "experiment.started", nil, &next)
	})
	if err != nil {
		return Experiment{}, err
	}
	out, _ := s.Experiment(key)
	return out, nil
}

func (s *Store) StopExperiment(ctx context.Context, key, project string) (Experiment, error) {
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		old, err := s.ownedExperiment(key, project)
		if err != nil {
			return err
		}
		if old.State != ExperimentRunning {
			return fmt.Errorf("%w: experiment %s is not running", ErrConflict, key)
		}
		next := *old
		now := s.crNow().UTC().Truncate(time.Millisecond)
		next.State, next.StoppedAt = ExperimentStopped, &now
		if _, err := tx.ExecContext(ctx, `UPDATE experiments SET state=?,stopped_at=? WHERE id=?`, next.State, now.UnixMilli(), next.id); err != nil {
			return err
		}
		s.keepExperiment(tx, &next, true)
		return s.experimentEvent(ctx, tx, "experiment.stopped", nil, &next)
	})
	if err != nil {
		return Experiment{}, err
	}
	out, _ := s.Experiment(key)
	return out, nil
}

func (s *Store) ShippedState(key, project string, variant int) (State, Experiment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, err := s.ownedExperiment(key, project)
	if err != nil {
		return State{}, Experiment{}, err
	}
	if e.State != ExperimentStopped {
		return State{}, Experiment{}, fmt.Errorf("%w: stop experiment %s before you ship a variant", ErrConflict, key)
	}
	if e.ShipCR != nil {
		return State{}, Experiment{}, fmt.Errorf("%w: change request %d already ships experiment %s", ErrConflict, *e.ShipCR, key)
	}
	if variant < 0 || variant >= len(e.Variants) {
		return State{}, Experiment{}, fmt.Errorf("%w: experiment %s has no variant %d", ErrInvalid, key, variant)
	}
	if other := s.runningExperiment(e.Env, e.Flag); other != nil {
		return State{}, Experiment{}, experimentLocked(other, "its rules are locked")
	}
	st := s.state[e.Env][e.Flag]
	if e.Rule >= len(st.Rules) {
		return State{}, Experiment{}, fmt.Errorf("%w: the rule of experiment %s no longer exists", ErrConflict, key)
	}
	was, err := json.Marshal(e.Variants)
	if err != nil {
		return State{}, Experiment{}, err
	}
	is, err := json.Marshal(st.Rules[e.Rule].Variants)
	if err != nil {
		return State{}, Experiment{}, err
	}
	if string(was) != string(is) || st.Rules[e.Rule].UnitAttr() != e.UnitAttr {
		return State{}, Experiment{}, fmt.Errorf("%w: the rule of experiment %s changed after the experiment; edit the flag instead", ErrConflict, key)
	}
	st.Rules = slices.Clone(st.Rules)
	st.Rules[e.Rule].Value, st.Rules[e.Rule].Variants = e.Variants[variant].Value, nil
	return st, s.experimentView(e), nil
}

func (s *Store) saveShipping(ctx context.Context, tx *sql.Tx, next *Experiment) error {
	if _, err := tx.ExecContext(ctx, `UPDATE experiments SET shipped=?,shipping=?,ship_request=? WHERE id=?`,
		next.Shipped, next.Shipping, next.ShipCR, next.id); err != nil {
		return err
	}
	s.keepExperiment(tx, next, false)
	return nil
}

func (s *Store) MarkShippedTx(ctx context.Context, tx *sql.Tx, key, project string, variant int, request *int64) error {
	old, err := s.ownedExperiment(key, project)
	if err != nil {
		return err
	}
	next := *old
	if request != nil {
		next.Shipping, next.ShipCR = &variant, request
		return s.saveShipping(ctx, tx, &next)
	}
	next.Shipped = &variant
	if err := s.saveShipping(ctx, tx, &next); err != nil {
		return err
	}
	return s.experimentEvent(ctx, tx, "experiment.shipped", nil, &next)
}

func (s *Store) FinishShipRequest(ctx context.Context, tx *sql.Tx, cr ChangeRequest) error {
	for _, old := range s.experiments {
		if old.ShipCR == nil || *old.ShipCR != cr.ID {
			continue
		}
		next := *old
		next.Shipping, next.ShipCR = nil, nil
		if cr.State != "applied" || !shipsVariant(old, cr.Changes) {
			return s.saveShipping(ctx, tx, &next)
		}
		next.Shipped = old.Shipping
		if err := s.saveShipping(ctx, tx, &next); err != nil {
			return err
		}
		return s.experimentEvent(ctx, tx, "experiment.shipped", nil, &next)
	}
	return nil
}

func shipsVariant(e *Experiment, changes []Change) bool {
	for _, c := range changes {
		if c.Flag == e.Flag && c.Op == "set_state" && c.Payload != nil && e.Rule < len(c.Payload.Rules) {
			rule := c.Payload.Rules[e.Rule]
			return len(rule.Variants) == 0 && string(rule.Value) == string(e.Variants[*e.Shipping].Value)
		}
	}
	return false
}

func (s *Store) DeleteExperiment(ctx context.Context, key, project string) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		e, err := s.ownedExperiment(key, project)
		if err != nil {
			return err
		}
		if e.State == ExperimentRunning {
			return fmt.Errorf("%w: stop experiment %s before you delete it", ErrConflict, key)
		}
		if err := s.dropExperiment(ctx, tx, e); err != nil {
			return err
		}
		s.deferAfterCommit(tx, func() {
			s.mu.Lock()
			delete(s.experiments, key)
			s.mu.Unlock()
		})
		return nil
	})
}

func (s *Store) dropExperiment(ctx context.Context, tx *sql.Tx, e *Experiment) error {
	for _, q := range []string{
		`INSERT OR IGNORE INTO experiment_purges(experiment) VALUES(?)`,
		`DELETE FROM experiment_totals WHERE experiment=?`,
		`DELETE FROM experiments WHERE id=?`,
	} {
		if _, err := tx.ExecContext(ctx, q, e.id); err != nil {
			return err
		}
	}
	return s.experimentEvent(ctx, tx, "experiment.deleted", e, nil)
}

func (s *Store) dropExperiments(ctx context.Context, tx *sql.Tx, match func(*Experiment) bool) error {
	for _, e := range s.experiments {
		if match(e) {
			if err := s.dropExperiment(ctx, tx, e); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) forgetExperiments(match func(*Experiment) bool) {
	for key, e := range s.experiments {
		if match(e) {
			delete(s.experiments, key)
		}
	}
}

const (
	experimentUnitRetention    = 90 * 24 * time.Hour
	experimentPendingRetention = 10 * time.Minute
	experimentBatchRetention   = time.Hour
	experimentPurgeChunk       = 5000
)

func (s *Store) PurgeExperiments(ctx context.Context) error {
	now := s.crNow()
	var queue []int64
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM experiment_batches WHERE at < ?`, now.Add(-experimentBatchRetention).UnixMilli()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM experiment_pending WHERE received_at < ?`, now.Add(-experimentPendingRetention).UnixMilli()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO experiment_purges(experiment) SELECT id FROM experiments WHERE state=? AND purged=0 AND stopped_at < ?`,
			ExperimentStopped, now.Add(-experimentUnitRetention).UnixMilli()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE experiments SET purged=1,salt=x'' WHERE id IN (SELECT experiment FROM experiment_purges)`); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT experiment FROM experiment_purges ORDER BY experiment`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			queue = append(queue, id)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for _, id := range queue {
		for done := false; !done; {
			if err := s.WithTx(ctx, func(tx *sql.Tx) error {
				var err error
				done, err = purgeExperimentRows(ctx, tx, id)
				return err
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func purgeExperimentRows(ctx context.Context, tx *sql.Tx, id int64) (bool, error) {
	for _, q := range []string{
		`DELETE FROM experiment_pending WHERE id IN (SELECT id FROM experiment_pending WHERE experiment=? LIMIT ?)`,
		`DELETE FROM experiment_values WHERE (experiment,metric,unit) IN (SELECT experiment,metric,unit FROM experiment_values WHERE experiment=? LIMIT ?)`,
		`DELETE FROM experiment_units WHERE (experiment,unit) IN (SELECT experiment,unit FROM experiment_units WHERE experiment=? LIMIT ?)`,
	} {
		result, err := tx.ExecContext(ctx, q, id, experimentPurgeChunk)
		if err != nil {
			return false, err
		}
		if n, err := result.RowsAffected(); err != nil || n > 0 {
			return false, err
		}
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM experiment_purges WHERE experiment=?`, id)
	return err == nil, err
}
