package store

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/redcapedev/bullship/eval"
)

type FlagDef struct {
	Key         string `json:"key"`
	Description string `json:"description"`
	Project     string `json:"project"`
	FlagDetails
}

type FlagDetails struct {
	Owner    string `json:"owner"`
	Purpose  string `json:"purpose"`
	RemoveBy string `json:"remove_by"`
}

type FlagDetailsPatch struct {
	Owner    *string `json:"owner,omitempty"`
	Purpose  *string `json:"purpose,omitempty"`
	RemoveBy *string `json:"remove_by,omitempty"`
}

type Env struct {
	Key        string `json:"key"`
	Name       string `json:"name"`
	Production bool   `json:"production"`
}

// State is a flag's configuration in one environment.
type State struct {
	Enabled bool            `json:"enabled"`
	Default json.RawMessage `json:"default"`
	Rules   []eval.Rule     `json:"rules"`
	Version int64           `json:"version"`
}

type CRSettings struct {
	Project           string `json:"project"`
	Env               string `json:"env"`
	Enabled           bool   `json:"enabled"`
	RequiredApprovals int    `json:"required_approvals"`
}

type FlagView struct {
	Key         string `json:"key"`
	Description string `json:"description"`
	Project     string `json:"project"`
	FlagDetails
	Environments map[string]State `json:"environments"`
}

const (
	flagColumns  = `key,description,project,owner,purpose,remove_by`
	maxFlagOwner = 200
)

func scanFlagDef(row interface{ Scan(...any) error }) (FlagDef, error) {
	var d FlagDef
	err := row.Scan(&d.Key, &d.Description, &d.Project, &d.Owner, &d.Purpose, &d.RemoveBy)
	return d, err
}

func flagDefTx(ctx context.Context, tx *sql.Tx, key string) (FlagDef, error) {
	return scanFlagDef(tx.QueryRowContext(ctx, `SELECT `+flagColumns+` FROM flags WHERE key=?`, key))
}

func (d FlagDetails) Validate() error {
	if len(d.Owner) > maxFlagOwner || !validCodeLabel(d.Owner) || strings.TrimSpace(d.Owner) != d.Owner {
		return fmt.Errorf("%w: owner is at most %d bytes, without control characters or spaces around it", ErrInvalid, maxFlagOwner)
	}
	if !slices.Contains([]string{"", "release", "experiment", "operational", "permission"}, d.Purpose) {
		return fmt.Errorf("%w: purpose %q is not release, experiment, operational or permission", ErrInvalid, d.Purpose)
	}
	if d.RemoveBy != "" {
		if _, err := time.Parse(time.DateOnly, d.RemoveBy); err != nil {
			return fmt.Errorf("%w: remove_by %q is not a date like 2027-01-31", ErrInvalid, d.RemoveBy)
		}
	}
	return nil
}

func (p FlagDetailsPatch) Apply(d FlagDetails) FlagDetails {
	for _, field := range []struct {
		wanted *string
		target *string
	}{{p.Owner, &d.Owner}, {p.Purpose, &d.Purpose}, {p.RemoveBy, &d.RemoveBy}} {
		if field.wanted != nil {
			*field.target = *field.wanted
		}
	}
	return d
}

// zeroState is what a flag has in an environment without stored state.
func zeroState() State {
	return State{Default: json.RawMessage(`false`), Rules: []eval.Rule{}}
}

// envSnap is an immutable snapshot of one environment plus memoised project-scoped views.
type envSnap struct {
	all     *configView
	project map[string]string // flag key -> project
	views   sync.Map          // key "a,b" -> *configView
}

type configView struct {
	cfg  *eval.Config
	json func() ([]byte, error)
}

func newConfigView(cfg *eval.Config) *configView {
	return &configView{cfg: cfg, json: sync.OnceValues(func() ([]byte, error) { return json.Marshal(cfg) })}
}

// Store keeps flag definitions, environments and per-environment state in memory
// (read path never touches SQLite); SQLite is the durable copy, written first.
// ponytail: whole dataset in RAM; fine for thousands of flags, add LRU/paging beyond that.
//
// Two locks keep reads off the disk. wmu serialises writers and is held across the
// SQLite write. mu guards the maps and is held only for the in-memory swap, so a slow
// or stalled disk never blocks an evaluation. A writer holding wmu may read the maps
// without mu, because nothing else mutates them.
type Store struct {
	db          *sql.DB
	wmu         sync.Mutex
	mu          sync.RWMutex
	defs        map[string]FlagDef
	envs        map[string]Env
	projects    map[string]Project
	segments    map[string]SegmentDef
	state       map[string]map[string]State // env key -> flag key -> state
	crSettings  map[[2]string]CRSettings
	experiments map[string]*Experiment
	crHooks     []func(context.Context, *sql.Tx, ChangeRequest)
	sched       CRScheduler
	afterMu     sync.Mutex
	afterCommit map[*sql.Tx][]func()
	Broker      *Broker // wakes the streams of an environment after a write
	snaps       map[string]*envSnap
	versions    map[string]int64
	crNow       func() time.Time
}

// New loads every row into memory. db must be open and migrated.
func New(db *sql.DB) (*Store, error) {
	s := &Store{
		db: db, defs: map[string]FlagDef{}, projects: map[string]Project{}, segments: map[string]SegmentDef{}, envs: map[string]Env{},
		state: map[string]map[string]State{}, crSettings: map[[2]string]CRSettings{},
		afterCommit: map[*sql.Tx][]func(){},
		Broker:      NewBroker(), snaps: map[string]*envSnap{}, versions: map[string]int64{}, crNow: time.Now,
	}
	rows, err := db.Query(`SELECT ` + flagColumns + ` FROM flags`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		d, err := scanFlagDef(rows)
		if err != nil {
			return nil, err
		}
		s.defs[d.Key] = d
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	prows, err := db.Query(`SELECT key, name, description, visibility FROM projects`)
	if err != nil {
		return nil, err
	}
	defer prows.Close()
	for prows.Next() {
		var p Project
		if err := prows.Scan(&p.Key, &p.Name, &p.Description, &p.Visibility); err != nil {
			return nil, err
		}
		s.projects[p.Key] = p
	}
	if err := prows.Err(); err != nil {
		return nil, err
	}

	segrows, err := db.Query(`SELECT key, name, description, project, conditions FROM segments`)
	if err != nil {
		return nil, err
	}
	defer segrows.Close()
	for segrows.Next() {
		var d SegmentDef
		var conditions string
		if err := segrows.Scan(&d.Key, &d.Name, &d.Description, &d.Project, &conditions); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(conditions), &d.Conditions); err != nil {
			return nil, fmt.Errorf("segment %s conditions: %w", d.Key, err)
		}
		s.segments[d.Key] = d
	}
	if err := segrows.Err(); err != nil {
		return nil, err
	}

	erows, err := db.Query(`SELECT key, name, production FROM environments`)
	if err != nil {
		return nil, err
	}
	defer erows.Close()
	for erows.Next() {
		var e Env
		if err := erows.Scan(&e.Key, &e.Name, &e.Production); err != nil {
			return nil, err
		}
		s.envs[e.Key] = e
		s.state[e.Key] = map[string]State{}
	}
	if err := erows.Err(); err != nil {
		return nil, err
	}

	srows, err := db.Query(`SELECT flag_key, env_key, enabled, def, rules, version FROM flag_env`)
	if err != nil {
		return nil, err
	}
	defer srows.Close()
	for srows.Next() {
		var fk, ek, def, rules string
		var st State
		if err := srows.Scan(&fk, &ek, &st.Enabled, &def, &rules, &st.Version); err != nil {
			return nil, err
		}
		st.Default = json.RawMessage(def)
		if err := json.Unmarshal([]byte(rules), &st.Rules); err != nil {
			return nil, fmt.Errorf("flag %s env %s rules: %w", fk, ek, err)
		}
		if st.Rules == nil {
			st.Rules = []eval.Rule{}
		}
		// rows of deleted flags/envs are never written (deletes cascade), but skip orphans defensively
		if _, ok := s.defs[fk]; !ok {
			continue
		}
		if m, ok := s.state[ek]; ok {
			m[fk] = st
		}
	}
	if err := srows.Err(); err != nil {
		return nil, err
	}
	crows, err := db.Query(`SELECT project,env,enabled,required_approvals FROM cr_settings`)
	if err != nil {
		return nil, err
	}
	defer crows.Close()
	for crows.Next() {
		var setting CRSettings
		if err := crows.Scan(&setting.Project, &setting.Env, &setting.Enabled, &setting.RequiredApprovals); err != nil {
			return nil, err
		}
		s.crSettings[[2]string{setting.Project, setting.Env}] = setting
	}
	if err := crows.Err(); err != nil {
		return nil, err
	}
	if err := crows.Close(); err != nil {
		return nil, err
	}
	if s.experiments, err = loadExperiments(db); err != nil {
		return nil, err
	}
	s.rebuildAll()
	return s, nil
}

// rebuild creates an immutable eval.Config for env. Caller must hold s.mu.
func (s *Store) rebuild(env string) {
	if _, ok := s.envs[env]; !ok {
		delete(s.snaps, env)
		return
	}
	flags := make(map[string]eval.Flag, len(s.defs))
	projects := make(map[string]string, len(s.defs))
	for key, d := range s.defs {
		f, _ := s.merged(env, key)
		flags[key] = f
		projects[key] = d.Project
	}
	segments := make(map[string]eval.Segment, len(s.segments))
	for key, d := range s.segments {
		segments[key] = eval.Segment{Key: key, Conditions: d.Conditions}
	}
	s.versions[env]++
	s.snaps[env] = &envSnap{
		all:     newConfigView(&eval.Config{Version: s.versions[env], Flags: flags, Segments: segments}),
		project: projects,
	}
}

// rebuildAll rebuilds every environment's snapshot. Caller must hold s.mu.
func (s *Store) rebuildAll() {
	for env := range s.envs {
		s.rebuild(env)
	}
}

// Config returns an immutable snapshot for env, optionally filtered to projects.
// nil projects or any element "*" means all projects. The second result is false
// for an unknown environment.
func (s *Store) Config(env string, projects []string) (*eval.Config, bool) {
	v, ok := s.view(env, projects)
	if !ok {
		return nil, false
	}
	return v.cfg, true
}

func (s *Store) ConfigJSON(env string, projects []string) ([]byte, error) {
	v, ok := s.view(env, projects)
	if !ok {
		return nil, fmt.Errorf("%w: environment %s", ErrNotFound, env)
	}
	return v.json()
}

func (s *Store) view(env string, projects []string) (*configView, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snap, ok := s.snaps[env]
	if !ok {
		return nil, false
	}
	all := false
	if projects == nil {
		all = true
	} else {
		for _, p := range projects {
			if p == "*" {
				all = true
				break
			}
		}
	}
	if all {
		return snap.all, true
	}
	sorted := make([]string, len(projects))
	copy(sorted, projects)
	sort.Strings(sorted)
	key := strings.Join(sorted, ",")
	if v, ok := snap.views.Load(key); ok {
		return v.(*configView), true
	}
	allowed := make(map[string]struct{}, len(sorted))
	for _, p := range sorted {
		allowed[p] = struct{}{}
	}
	filtered := make(map[string]eval.Flag, len(sorted))
	segments := make(map[string]eval.Segment)
	for k, f := range snap.all.cfg.Flags {
		if _, ok := allowed[snap.project[k]]; ok {
			filtered[k] = f
			for _, rule := range f.Rules {
				for _, key := range rule.Segments {
					if segment, ok := snap.all.cfg.Segments[key]; ok {
						segments[key] = segment
					}
				}
			}
		}
	}
	v, _ := snap.views.LoadOrStore(key, newConfigView(&eval.Config{Version: snap.all.cfg.Version, Flags: filtered, Segments: segments}))
	return v.(*configView), true
}

// merged builds the evaluable Flag; caller holds s.mu.
func (s *Store) merged(env, key string) (eval.Flag, bool) {
	if _, ok := s.envs[env]; !ok {
		return eval.Flag{}, false
	}
	d, ok := s.defs[key]
	if !ok {
		return eval.Flag{}, false
	}
	st, ok := s.state[env][key]
	if !ok {
		st = zeroState()
	}
	f := eval.Flag{Key: key, Description: d.Description, Enabled: st.Enabled, Default: st.Default, Rules: st.Rules}
	if e := s.runningExperiment(env, key); e != nil {
		f.Experiment = e.marker()
	}
	return f, true
}

// Get returns the flag as configured in env; false when env or flag is unknown.
func (s *Store) Get(env, key string) (eval.Flag, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.merged(env, key)
}

// FlagProject returns the project owning a flag without reading SQLite.
func (s *Store) FlagProject(key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.defs[key]
	return d.Project, ok
}

// StateOf returns the effective state of key in env; false when env or flag is unknown.
func (s *Store) StateOf(env, key string) (State, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, ok := s.envs[env]; !ok {
		return State{}, false
	}
	if _, ok := s.defs[key]; !ok {
		return State{}, false
	}
	st, ok := s.state[env][key]
	if !ok {
		st = zeroState()
	}
	return st, true
}

// List returns flag views sorted by key; project "" means all projects.
func (s *Store) List(project string) []FlagView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]FlagView, 0, len(s.defs))
	for k, d := range s.defs {
		if project != "" && d.Project != project {
			continue
		}
		v := FlagView{Key: k, Description: d.Description, Project: d.Project, FlagDetails: d.FlagDetails, Environments: make(map[string]State, len(s.envs))}
		for e := range s.envs {
			st, ok := s.state[e][k]
			if !ok {
				st = zeroState()
			}
			v.Environments[e] = st
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (s *Store) EvaluateAll(env string, ctx map[string]any) (map[string]json.RawMessage, bool) {
	cfg, ok := s.Config(env, nil)
	if !ok {
		return nil, false
	}
	return cfg.EvaluateAll(ctx), true
}

func (s *Store) Envs() []Env {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Env, 0, len(s.envs))
	for _, e := range s.envs {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// tx runs fn in a transaction; the caller updates memory only if it returns nil.
func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// WithTx serializes a transaction with other Store writes.
func (s *Store) WithTx(ctx context.Context, fn func(*sql.Tx) error) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			tx.Rollback()
			s.discardAfterCommit(tx)
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	s.runAfterCommit(tx)
	return nil
}

type FlagOrigin struct {
	Project string
	Live    bool
}

func (s *Store) FlagOriginTx(ctx context.Context, tx *sql.Tx, key string) (FlagOrigin, error) {
	if project, ok := s.FlagProject(key); ok {
		return FlagOrigin{Project: project, Live: true}, nil
	}
	var origin FlagOrigin
	err := tx.QueryRowContext(ctx, `SELECT project FROM deleted_flags WHERE flag_key=?`, key).Scan(&origin.Project)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return FlagOrigin{}, err
	}
	return origin, nil
}

func (s *Store) PatchFlagTx(ctx context.Context, tx *sql.Tx, d FlagDef, patch FlagDetailsPatch) (FlagDef, error) {
	d.FlagDetails = patch.Apply(s.defs[d.Key].FlagDetails)
	return d, s.PutFlagTx(ctx, tx, d)
}

func (s *Store) checkRecreate(ctx context.Context, tx *sql.Tx, d FlagDef) error {
	origin, err := s.FlagOriginTx(ctx, tx, d.Key)
	if err != nil || origin.Project == "" {
		return err
	}
	if origin.Project != d.Project {
		for env := range s.envs {
			if s.crProtected(origin.Project, env) {
				return fmt.Errorf("%w: %s was deleted from project %s, which requires change requests in %s, so it can only be created there again", ErrConflict, d.Key, origin.Project, env)
			}
		}
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM deleted_flags WHERE flag_key=?`, d.Key)
	return err
}

// PutFlag creates a flag or updates its description and project (empty means
// "default"; unknown project is ErrNotFound); per-environment state is untouched.
func (s *Store) PutFlag(ctx context.Context, d FlagDef) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		return s.PutFlagTx(ctx, tx, d)
	})
}

func (s *Store) PutFlagTx(ctx context.Context, tx *sql.Tx, d FlagDef) error {
	if !ValidKey(d.Key) {
		return fmt.Errorf("%w: flag key %q", ErrInvalid, d.Key)
	}
	if err := d.Validate(); err != nil {
		return err
	}
	if d.Project == "" {
		d.Project = "default"
	}
	if _, ok := s.projects[d.Project]; !ok {
		return fmt.Errorf("%w: project %s", ErrNotFound, d.Project)
	}
	if old, ok := s.defs[d.Key]; ok && old.Project != d.Project {
		if err := s.checkNoExperiment("it cannot move to another project", func(e *Experiment) bool { return e.Flag == d.Key }); err != nil {
			return err
		}
		for env := range s.envs {
			if s.crProtected(old.Project, env) {
				return fmt.Errorf("%w: project %s requires change requests in %s, so %s cannot leave it", ErrConflict, old.Project, env, d.Key)
			}
		}
		for env, m := range s.state {
			if st, ok := m[d.Key]; ok {
				if s.crProtected(d.Project, env) {
					return fmt.Errorf("%w: project %s requires change requests in %s, where %s already has a state", ErrConflict, d.Project, env, d.Key)
				}
				if err := s.validateRuleSegments(d.Project, st.Rules); err != nil {
					return fmt.Errorf("%w: %s in %s", err, d.Key, env)
				}
			}
		}
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM flags WHERE key=?`, d.Key).Scan(&count); err != nil {
		return err
	}
	var before json.RawMessage
	if count > 0 {
		old, err := flagDefTx(ctx, tx, d.Key)
		if err != nil {
			return err
		}
		encoded, err := json.Marshal(old)
		if err != nil {
			return err
		}
		before = encoded
	} else if err := s.checkRecreate(ctx, tx, d); err != nil {
		return err
	}
	if old, ok := s.defs[d.Key]; ok && old.Project != d.Project {
		if err := s.endReleasePlans(ctx, tx, "flag=?", d.Key, "flag moved to another project"); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO flags(key,description,project,owner,purpose,remove_by,created_at) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(key) DO UPDATE SET description=excluded.description, project=excluded.project,
			owner=excluded.owner, purpose=excluded.purpose, remove_by=excluded.remove_by`,
		d.Key, d.Description, d.Project, d.Owner, d.Purpose, d.RemoveBy, s.crNow().Unix())
	if err != nil {
		return err
	}
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	typ := "flag.updated"
	if count == 0 {
		typ = "flag.created"
	}
	if err := recordEvent(ctx, tx, Event{Type: typ, Project: d.Project, Flag: d.Key, Before: before, Data: data}); err != nil {
		return err
	}
	s.deferAfterCommit(tx, func() {
		s.mu.Lock()
		old, existed := s.defs[d.Key]
		s.defs[d.Key] = d
		if existed && old.Description == d.Description && old.Project == d.Project {
			s.mu.Unlock()
			return
		}
		s.rebuildAll()
		s.mu.Unlock()
		s.Broker.PublishAll()
	})
	return nil
}

func servesValue(st State) bool {
	return st.Enabled || len(st.Default) > 0 && string(bytes.TrimSpace(st.Default)) != "false"
}

func (s *Store) DeleteFlag(ctx context.Context, key string) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		return s.DeleteFlagTx(ctx, tx, key)
	})
}

func (s *Store) DeleteFlagTx(ctx context.Context, tx *sql.Tx, key string) error {
	if !ValidKey(key) {
		return fmt.Errorf("%w: flag key %q", ErrInvalid, key)
	}
	if _, ok := s.defs[key]; !ok {
		return fmt.Errorf("%w: flag %s", ErrNotFound, key)
	}
	ofFlag := func(e *Experiment) bool { return e.Flag == key }
	if err := s.checkNoExperiment("it cannot be deleted", ofFlag); err != nil {
		return err
	}
	project := s.defs[key].Project
	for env, states := range s.state {
		if st, ok := states[key]; ok && servesValue(st) && s.crProtected(project, env) && !CRBypass(ctx) {
			return fmt.Errorf("%w: change request required", ErrConflict)
		}
	}
	before, err := flagDefTx(ctx, tx, key)
	if err != nil {
		return err
	}
	beforeJSON, err := json.Marshal(before)
	if err != nil {
		return err
	}
	if err := s.endReleasePlans(ctx, tx, "flag=?", key, "flag deleted"); err != nil {
		return err
	}
	if err := s.dropExperiments(ctx, tx, ofFlag); err != nil {
		return err
	}
	if err := keepVersions(ctx, tx, "flag_key=?", key); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM flag_env WHERE flag_key=?`, key); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM eval_counts WHERE flag=?`, key); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM eval_counts_daily WHERE flag=?`, key); err != nil {
		return err
	}
	if err := deleteCodeRefsOfFlag(ctx, tx, key); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM flags WHERE key=?`, key); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO deleted_flags(flag_key,project) VALUES(?,?)
		ON CONFLICT(flag_key) DO UPDATE SET project=excluded.project`, key, project); err != nil {
		return err
	}
	if err := recordEvent(ctx, tx, Event{Type: "flag.deleted", Project: project, Flag: key, Before: beforeJSON}); err != nil {
		return err
	}
	s.deferAfterCommit(tx, func() {
		s.mu.Lock()
		delete(s.defs, key)
		s.forgetExperiments(ofFlag)
		for _, m := range s.state {
			delete(m, key)
		}
		s.rebuildAll()
		s.mu.Unlock()
		s.Broker.PublishAll()
	})
	return nil
}

func (s *Store) PutEnv(ctx context.Context, key, name string, production *bool) (Env, error) {
	e := Env{Key: key}
	if !ValidKey(e.Key) {
		return e, fmt.Errorf("%w: environment key %q", ErrInvalid, e.Key)
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	e.Name = cmp.Or(name, s.envs[key].Name, key)
	e.Production = s.envs[key].Production
	if production != nil {
		e.Production = *production
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM environments WHERE key=?`, e.Key).Scan(&count); err != nil {
			return err
		}
		var before json.RawMessage
		if count > 0 {
			var old Env
			if err := tx.QueryRowContext(ctx, `SELECT key,name,production FROM environments WHERE key=?`, e.Key).
				Scan(&old.Key, &old.Name, &old.Production); err != nil {
				return err
			}
			encoded, err := json.Marshal(old)
			if err != nil {
				return err
			}
			before = encoded
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO environments(key,name,production) VALUES(?,?,?)
			ON CONFLICT(key) DO UPDATE SET name=excluded.name, production=excluded.production`, e.Key, e.Name, e.Production)
		if err != nil {
			return err
		}
		data, err := json.Marshal(e)
		if err != nil {
			return err
		}
		typ := "env.updated"
		if count == 0 {
			typ = "env.created"
		}
		return recordEvent(ctx, tx, Event{Type: typ, Env: e.Key, Before: before, Data: data})
	})
	if err != nil {
		return e, err
	}
	s.mu.Lock()
	s.envs[e.Key] = e
	if s.state[e.Key] == nil {
		s.state[e.Key] = map[string]State{}
	}
	s.rebuild(e.Key)
	s.mu.Unlock()
	return e, nil
}

// DeleteEnv removes an environment and its state; the last environment cannot be deleted.
func (s *Store) DeleteEnv(ctx context.Context, key string, inTx ...func(*sql.Tx) error) error {
	if !ValidKey(key) {
		return fmt.Errorf("%w: environment key %q", ErrInvalid, key)
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if _, ok := s.envs[key]; !ok {
		return fmt.Errorf("%w: environment %s", ErrNotFound, key)
	}
	if len(s.envs) == 1 {
		return fmt.Errorf("%w: cannot delete the last environment", ErrConflict)
	}
	ofEnv := func(e *Experiment) bool { return e.Env == key }
	if err := s.checkNoExperiment("the environment cannot be deleted", ofEnv); err != nil {
		return err
	}
	for id, setting := range s.crSettings {
		if id[1] == key && setting.Enabled {
			return fmt.Errorf("%w: environment %s still requires change requests in at least one project; turn that off first", ErrConflict, key)
		}
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := noOpenChangeRequests(ctx, tx, "env=?", key); err != nil {
			return err
		}
		var before Env
		if err := tx.QueryRowContext(ctx, `SELECT key,name,production FROM environments WHERE key=?`, key).
			Scan(&before.Key, &before.Name, &before.Production); err != nil {
			return err
		}
		beforeJSON, err := json.Marshal(before)
		if err != nil {
			return err
		}
		if err := s.endReleasePlans(ctx, tx, "env=?", key, "environment deleted"); err != nil {
			return err
		}
		if err := s.dropExperiments(ctx, tx, ofEnv); err != nil {
			return err
		}
		if err := keepVersions(ctx, tx, "env_key=?", key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM flag_env WHERE env_key=?`, key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM eval_counts WHERE env=?`, key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM eval_counts_daily WHERE env=?`, key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cr_settings WHERE env=?`, key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM environments WHERE key=?`, key); err != nil {
			return err
		}
		for _, fn := range inTx {
			if err := fn(tx); err != nil {
				return err
			}
		}
		return recordEvent(ctx, tx, Event{Type: "env.deleted", Env: key, Before: beforeJSON})
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.envs, key)
	s.forgetExperiments(ofEnv)
	delete(s.state, key)
	delete(s.snaps, key)
	delete(s.versions, key)
	for id := range s.crSettings {
		if id[1] == key {
			delete(s.crSettings, id)
		}
	}
	s.mu.Unlock()
	s.Broker.CloseEnv(key)
	return nil
}

// PutState sets a flag's state in one environment; both must exist.
func (s *Store) PutState(ctx context.Context, env, key string, st State) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		return s.PutStateTx(ctx, tx, env, key, st)
	})
}

func (s *Store) CheckStateVersion(env, key string, version int64) error {
	if current, ok := s.StateOf(env, key); ok && current.Version != version {
		return fmt.Errorf("%w: %s in %s has version %d, not %d", ErrPreconditionFailed, key, env, current.Version, version)
	}
	return nil
}

func (s *Store) PutStateTx(ctx context.Context, tx *sql.Tx, env, key string, st State) error {
	for _, k := range []string{env, key} {
		if !ValidKey(k) {
			return fmt.Errorf("%w: key %q", ErrInvalid, k)
		}
	}
	if len(st.Default) == 0 {
		st.Default = json.RawMessage(`false`)
	}
	if st.Rules == nil {
		st.Rules = []eval.Rule{}
	}
	project, ok := s.FlagProject(key)
	if !ok {
		return fmt.Errorf("%w: flag %s", ErrNotFound, key)
	}
	if err := s.ValidateState(project, st); err != nil {
		return err
	}
	rules, err := json.Marshal(st.Rules)
	if err != nil {
		return fmt.Errorf("%w: rules: %v", ErrInvalid, err)
	}
	if !s.HasEnv(env) {
		return fmt.Errorf("%w: environment %s", ErrNotFound, env)
	}
	if s.crProtected(project, env) && !CRBypass(ctx) {
		return fmt.Errorf("%w: change request required", ErrConflict)
	}
	s.mu.RLock()
	err = s.validateRuleSegments(project, st.Rules)
	s.mu.RUnlock()
	if err != nil {
		return err
	}
	if err := s.checkExperimentState(env, key, &st); err != nil {
		return err
	}
	before := json.RawMessage("null")
	var currentEnabled bool
	var currentDefault, currentRules string
	var currentVersion int64
	if err := tx.QueryRowContext(ctx, `SELECT enabled, def, rules, version FROM flag_env WHERE flag_key=? AND env_key=?`, key, env).
		Scan(&currentEnabled, &currentDefault, &currentRules, &currentVersion); err == nil {
		current := State{Enabled: currentEnabled, Default: json.RawMessage(currentDefault), Rules: []eval.Rule{}, Version: currentVersion}
		if err := json.Unmarshal([]byte(currentRules), &current.Rules); err != nil {
			return fmt.Errorf("decode current state for %s/%s: %w", env, key, err)
		}
		before, err = json.Marshal(current)
		if err != nil {
			return err
		}
	} else if err != sql.ErrNoRows {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO flag_env(flag_key,env_key,enabled,def,rules,version) VALUES(?,?,?,?,?,
			1+coalesce((SELECT version FROM flag_env_versions WHERE flag_key=? AND env_key=?),0))
		ON CONFLICT(flag_key,env_key) DO UPDATE SET enabled=excluded.enabled, def=excluded.def, rules=excluded.rules, version=flag_env.version+1`,
		key, env, st.Enabled, string(st.Default), string(rules), key, env)
	if err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT version FROM flag_env WHERE flag_key=? AND env_key=?`, key, env).Scan(&st.Version); err != nil {
		return err
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := recordEvent(ctx, tx, Event{Type: "state.updated", Project: project, Env: env, Flag: key, Before: before, Data: data}); err != nil {
		return err
	}
	stored := st
	s.deferAfterCommit(tx, func() {
		s.mu.Lock()
		if states, exists := s.state[env]; exists {
			states[key] = stored
			s.rebuild(env)
		}
		s.mu.Unlock()
		s.Broker.Publish(env)
	})
	return nil
}

func keepVersions(ctx context.Context, tx *sql.Tx, where string, args ...any) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO flag_env_versions(flag_key,env_key,version)
		SELECT flag_key,env_key,version FROM flag_env WHERE `+where+`
		ON CONFLICT(flag_key,env_key) DO UPDATE SET version=excluded.version`, args...)
	return err
}

func (s *Store) ValidateState(project string, st State) error {
	if len(st.Default) > 0 && !json.Valid(st.Default) {
		return fmt.Errorf("%w: invalid state default", ErrInvalid)
	}
	for _, rule := range st.Rules {
		if err := rule.Validate(); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
	}
	s.mu.RLock()
	err := s.validateRuleSegments(project, st.Rules)
	s.mu.RUnlock()
	return err
}

// HasEnv reports whether an environment exists.
func (s *Store) HasEnv(key string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.envs[key]
	return ok
}

// CRSettings returns the configured approval policy, or the disabled default.
func (s *Store) CRSettings(project, env string) CRSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if setting, ok := s.crSettings[[2]string{project, env}]; ok {
		return setting
	}
	return CRSettings{Project: project, Env: env, RequiredApprovals: 1}
}

// CRRequired reports whether changes in a project/environment require approval.
func (s *Store) CRRequired(project, env string) bool {
	return s.CRSettings(project, env).Enabled
}

func (s *Store) crProtected(project, env string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.crSettings[[2]string{project, env}].Enabled
}

// PutCRSettings persists the approval policy and its audit event atomically.
func (s *Store) PutCRSettings(ctx context.Context, setting CRSettings) error {
	if !ValidKey(setting.Project) || !ValidKey(setting.Env) || setting.RequiredApprovals < 1 {
		return fmt.Errorf("%w: change request settings require valid project/environment and at least one approval", ErrInvalid)
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if _, ok := s.projects[setting.Project]; !ok {
		return fmt.Errorf("%w: project %s", ErrNotFound, setting.Project)
	}
	if _, ok := s.envs[setting.Env]; !ok {
		return fmt.Errorf("%w: environment %s", ErrNotFound, setting.Env)
	}
	before, err := json.Marshal(s.CRSettings(setting.Project, setting.Env))
	if err != nil {
		return err
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO cr_settings(project,env,enabled,required_approvals) VALUES(?,?,?,?)
			ON CONFLICT(project,env) DO UPDATE SET enabled=excluded.enabled, required_approvals=excluded.required_approvals`,
			setting.Project, setting.Env, setting.Enabled, setting.RequiredApprovals); err != nil {
			return err
		}
		data, err := json.Marshal(setting)
		if err != nil {
			return err
		}
		return recordEvent(ctx, tx, Event{Type: "cr.settings", Project: setting.Project, Env: setting.Env, Before: before, Data: data})
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.crSettings[[2]string{setting.Project, setting.Env}] = setting
	s.mu.Unlock()
	return nil
}

// ClearState removes the persisted state for one flag/environment.
func (s *Store) ClearState(ctx context.Context, env, key string) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		return s.ClearStateTx(ctx, tx, env, key)
	})
}

func (s *Store) ClearStateTx(ctx context.Context, tx *sql.Tx, env, key string) error {
	if !ValidKey(env) || !ValidKey(key) {
		return fmt.Errorf("%w: invalid environment or flag key", ErrInvalid)
	}
	if !s.HasEnv(env) {
		return fmt.Errorf("%w: environment %s", ErrNotFound, env)
	}
	project, ok := s.FlagProject(key)
	if !ok {
		return fmt.Errorf("%w: flag %s", ErrNotFound, key)
	}
	if s.crProtected(project, env) && !CRBypass(ctx) {
		return fmt.Errorf("%w: change request required", ErrConflict)
	}
	if err := s.checkExperimentState(env, key, nil); err != nil {
		return err
	}
	before := json.RawMessage("null")
	var current State
	var defJSON, rules string
	err := tx.QueryRowContext(ctx, `SELECT enabled,def,rules,version FROM flag_env WHERE flag_key=? AND env_key=?`, key, env).
		Scan(&current.Enabled, &defJSON, &rules, &current.Version)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if err == nil {
		current.Default = json.RawMessage(defJSON)
		if err := json.Unmarshal([]byte(rules), &current.Rules); err != nil {
			return err
		}
		before, err = json.Marshal(current)
		if err != nil {
			return err
		}
	}
	if err := keepVersions(ctx, tx, "flag_key=? AND env_key=?", key, env); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM flag_env WHERE flag_key=? AND env_key=?`, key, env); err != nil {
		return err
	}
	if err := recordEvent(ctx, tx, Event{Type: "state.updated", Project: project, Env: env, Flag: key, Before: before, Data: json.RawMessage("null")}); err != nil {
		return err
	}
	s.deferAfterCommit(tx, func() {
		s.mu.Lock()
		if states, exists := s.state[env]; exists {
			delete(states, key)
			s.rebuild(env)
		}
		s.mu.Unlock()
		s.Broker.Publish(env)
	})
	return nil
}

type crBypassKey struct{}

// WithCRBypass marks a trusted internal change-request application.
func WithCRBypass(ctx context.Context) context.Context {
	return context.WithValue(ctx, crBypassKey{}, true)
}

// CRBypass reports whether ctx carries the internal change-request bypass.
func CRBypass(ctx context.Context) bool {
	bypass, _ := ctx.Value(crBypassKey{}).(bool)
	return bypass
}
