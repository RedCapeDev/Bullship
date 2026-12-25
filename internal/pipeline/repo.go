package pipeline

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/redcapedev/bullship/internal/store"
)

const (
	maxLog       = 1 << 20
	runsWithLogs = 100
	purgeBatch   = 100
	removedLog   = "Log removed. Only the newest 100 runs of a pipeline keep their logs."
)

type Actor struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

type VersionInfo struct {
	Version   int       `json:"version"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

type Pipeline struct {
	ID        string        `json:"id"`
	Project   string        `json:"project"`
	Name      string        `json:"name"`
	Version   int           `json:"version"`
	Graph     *Graph        `json:"graph,omitempty"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
	Versions  []VersionInfo `json:"versions"`
}

type Run struct {
	ID          string            `json:"id"`
	PipelineID  string            `json:"pipeline_id"`
	Version     int               `json:"version"`
	ParentRunID string            `json:"parent_run_id"`
	ParentNode  string            `json:"parent_node"`
	Params      map[string]string `json:"params"`
	Status      string            `json:"status"`
	Actor       string            `json:"actor"`
	CreatedAt   time.Time         `json:"created_at"`
	StartedAt   *time.Time        `json:"started_at"`
	FinishedAt  *time.Time        `json:"finished_at"`
	Error       string            `json:"error"`
	Steps       []Step            `json:"steps,omitempty"`
}

type Step struct {
	RunID      string            `json:"run_id"`
	NodeID     string            `json:"node_id"`
	Status     StepState         `json:"status"`
	JobName    string            `json:"job_name"`
	Output     map[string]string `json:"output"`
	Log        string            `json:"log,omitempty"`
	StartedAt  *time.Time        `json:"started_at"`
	FinishedAt *time.Time        `json:"finished_at"`
	Error      string            `json:"error"`
}

type Release struct {
	PipelineID string    `json:"pipeline_id"`
	Env        string    `json:"env"`
	Version    string    `json:"version"`
	RunID      string    `json:"run_id"`
	At         time.Time `json:"at"`
}

type Repo struct {
	db  *sql.DB
	now func() time.Time
}

func NewRepo(db *sql.DB, now func() time.Time) *Repo { return &Repo{db: db, now: now} }

func ms(t time.Time) int64     { return t.UnixMilli() }
func unixMs(v int64) time.Time { return time.UnixMilli(v).UTC() }

func optMs(t *time.Time) any {
	if t == nil {
		return nil
	}
	return ms(*t)
}

func optTime(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := unixMs(v.Int64)
	return &t
}

func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

func notFound(what, id string) error { return fmt.Errorf("%w: %s %q", store.ErrNotFound, what, id) }

func (r *Repo) Lookup(ctx context.Context) Lookup {
	return func(id string, v int) (Graph, bool) {
		g, err := r.GetVersion(ctx, id, v)
		return g, err == nil
	}
}

func (r *Repo) Create(ctx context.Context, project, name string, g Graph, a Actor) (Pipeline, error) {
	if !store.ValidKey(project) {
		return Pipeline{}, invalid("invalid project %q", project)
	}
	if strings.TrimSpace(name) == "" {
		return Pipeline{}, invalid("name is required")
	}
	id := newID()
	if err := g.Validate(id, r.Lookup(ctx)); err != nil {
		return Pipeline{}, err
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return Pipeline{}, err
	}
	now := ms(r.now())
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Pipeline{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO pipelines (id, project, name, version, created_at, updated_at) VALUES (?, ?, ?, 1, ?, ?)`, id, project, name, now, now); err != nil {
		return Pipeline{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO pipeline_versions (pipeline_id, version, graph, author, created_at) VALUES (?, 1, ?, ?, ?)`, id, string(raw), a.Name, now); err != nil {
		return Pipeline{}, err
	}
	if err := r.record(ctx, tx, a, "pipeline.created", id, map[string]any{"project": project, "name": name}); err != nil {
		return Pipeline{}, err
	}
	if err := tx.Commit(); err != nil {
		return Pipeline{}, err
	}
	return r.Get(ctx, id)
}

func (r *Repo) Save(ctx context.Context, id string, g Graph, a Actor) (Pipeline, error) {
	cur, err := r.Get(ctx, id)
	if err != nil {
		return Pipeline{}, err
	}
	if err := g.Validate(id, r.Lookup(ctx)); err != nil {
		return Pipeline{}, err
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return Pipeline{}, err
	}
	next := cur.Version + 1
	now := ms(r.now())
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Pipeline{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE pipelines SET version = ?, updated_at = ? WHERE id = ? AND version = ?`, next, now, id, cur.Version)
	if err != nil {
		return Pipeline{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Pipeline{}, fmt.Errorf("%w: pipeline %q changed concurrently", store.ErrConflict, id)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO pipeline_versions (pipeline_id, version, graph, author, created_at) VALUES (?, ?, ?, ?, ?)`, id, next, string(raw), a.Name, now); err != nil {
		return Pipeline{}, err
	}
	ev := map[string]any{"from": cur.Version, "to": next, "before": *cur.Graph, "after": g}
	if err := r.record(ctx, tx, a, "pipeline.saved", id, ev); err != nil {
		return Pipeline{}, err
	}
	if err := tx.Commit(); err != nil {
		return Pipeline{}, err
	}
	return r.Get(ctx, id)
}

func (r *Repo) Get(ctx context.Context, id string) (Pipeline, error) {
	var p Pipeline
	var created, updated int64
	err := r.db.QueryRowContext(ctx, `SELECT id, project, name, version, created_at, updated_at FROM pipelines WHERE id = ?`, id).
		Scan(&p.ID, &p.Project, &p.Name, &p.Version, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return Pipeline{}, notFound("pipeline", id)
	}
	if err != nil {
		return Pipeline{}, err
	}
	p.CreatedAt, p.UpdatedAt = unixMs(created), unixMs(updated)
	g, err := r.GetVersion(ctx, id, p.Version)
	if err != nil {
		return Pipeline{}, err
	}
	p.Graph = &g
	rows, err := r.db.QueryContext(ctx, `SELECT version, author, created_at FROM pipeline_versions WHERE pipeline_id = ? ORDER BY version`, id)
	if err != nil {
		return Pipeline{}, err
	}
	defer rows.Close()
	p.Versions = []VersionInfo{}
	for rows.Next() {
		var v VersionInfo
		var at int64
		if err := rows.Scan(&v.Version, &v.Author, &at); err != nil {
			return Pipeline{}, err
		}
		v.CreatedAt = unixMs(at)
		p.Versions = append(p.Versions, v)
	}
	return p, rows.Err()
}

func (r *Repo) GetVersion(ctx context.Context, id string, v int) (Graph, error) {
	var raw string
	err := r.db.QueryRowContext(ctx, `SELECT graph FROM pipeline_versions WHERE pipeline_id = ? AND version = ?`, id, v).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Graph{}, notFound("pipeline version", fmt.Sprintf("%s@%d", id, v))
	}
	if err != nil {
		return Graph{}, err
	}
	var g Graph
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		return Graph{}, err
	}
	if g.Nodes == nil {
		g.Nodes = []Node{}
	}
	if g.Edges == nil {
		g.Edges = []Edge{}
	}
	return g, nil
}

func (r *Repo) List(ctx context.Context) ([]Pipeline, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, project, name, version, created_at, updated_at FROM pipelines ORDER BY project, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Pipeline{}
	for rows.Next() {
		var p Pipeline
		var created, updated int64
		if err := rows.Scan(&p.ID, &p.Project, &p.Name, &p.Version, &created, &updated); err != nil {
			return nil, err
		}
		p.CreatedAt, p.UpdatedAt = unixMs(created), unixMs(updated)
		out = append(out, p)
	}
	return out, rows.Err()
}

func calledBy(ctx context.Context, tx *sql.Tx, id string) (string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT p.name, v.graph FROM pipelines p JOIN pipeline_versions v ON v.pipeline_id = p.id AND v.version = p.version WHERE p.id != ?`, id)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var name, raw string
		var g Graph
		if err := rows.Scan(&name, &raw); err != nil {
			return "", err
		}
		if err := json.Unmarshal([]byte(raw), &g); err != nil {
			return "", err
		}
		for _, nd := range g.Nodes {
			if nd.Type == "subflow" && nd.Params["pipeline"] == id {
				return name, nil
			}
		}
	}
	return "", rows.Err()
}

func (r *Repo) Delete(ctx context.Context, id string, a Actor) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pipelines WHERE id = ?`, id).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return notFound("pipeline", id)
	}
	var active int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE pipeline_id = ? AND status IN ('pending','running','waiting')`, id).Scan(&active); err != nil {
		return err
	}
	if active > 0 {
		return fmt.Errorf("%w: pipeline %q has an active run", store.ErrConflict, id)
	}
	caller, err := calledBy(ctx, tx, id)
	if err != nil {
		return err
	}
	if caller != "" {
		return fmt.Errorf("%w: pipeline %q is called by %q", store.ErrConflict, id, caller)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pipeline_versions WHERE pipeline_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pipelines WHERE id = ?`, id); err != nil {
		return err
	}
	if err := r.record(ctx, tx, a, "pipeline.deleted", id, map[string]any{}); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repo) writeWithEvent(ctx context.Context, a Actor, typ, target string, data any, write func(*sql.Tx) error) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := write(tx); err != nil {
		return err
	}
	if err := r.record(ctx, tx, a, typ, target, data); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repo) CreateRun(ctx context.Context, run Run, a Actor) (Run, error) {
	run.Actor = a.Name
	if run.ID == "" {
		run.ID = newID()
	}
	if run.Status == "" {
		run.Status = "pending"
	}
	if run.Params == nil {
		run.Params = map[string]string{}
	}
	if run.CreatedAt.IsZero() {
		run.CreatedAt = r.now()
	}
	params, err := json.Marshal(run.Params)
	if err != nil {
		return Run{}, err
	}
	started := map[string]any{"pipeline": run.PipelineID, "version": run.Version, "params": run.Params}
	err = r.writeWithEvent(ctx, a, "run.started", run.ID, started, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO runs (id, pipeline_id, version, parent_run_id, parent_node, params, status, actor, created_at, started_at, finished_at, error)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			run.ID, run.PipelineID, run.Version, run.ParentRunID, run.ParentNode, string(params), run.Status, run.Actor,
			ms(run.CreatedAt), optMs(run.StartedAt), optMs(run.FinishedAt), run.Error)
		return err
	})
	if err != nil {
		return Run{}, err
	}
	return r.GetRun(ctx, run.ID)
}

func (r *Repo) SetRun(ctx context.Context, id, status, errMsg string) error {
	n, err := r.setRun(ctx, r.db, id, status, errMsg)
	if err != nil {
		return err
	}
	if n == 0 {
		if _, err := r.GetRun(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repo) FinishRun(ctx context.Context, id, status, errMsg string, a Actor, typ string, data any) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	n, err := r.setRun(ctx, tx, id, status, errMsg)
	if err != nil || n == 0 {
		return err
	}
	if err := r.record(ctx, tx, a, typ, id, data); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Repo) setRun(ctx context.Context, x execer, id, status, errMsg string) (int64, error) {
	now := ms(r.now())
	done := status == "succeeded" || status == "failed" || status == "cancelled"
	res, err := x.ExecContext(ctx, `UPDATE runs SET status = ?, error = ?,
		started_at = CASE WHEN ? = 'running' AND started_at IS NULL THEN ? ELSE started_at END,
		finished_at = CASE WHEN ? THEN ? ELSE finished_at END WHERE id = ? AND status NOT IN ('succeeded','failed','cancelled')`,
		status, errMsg, status, now, done, now, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (r *Repo) PutStep(ctx context.Context, s Step) error {
	if s.Output == nil {
		s.Output = map[string]string{}
	}
	out, err := json.Marshal(s.Output)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO run_steps (run_id, node_id, status, job_name, output, log, started_at, finished_at, error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (run_id, node_id) DO UPDATE SET status = excluded.status, job_name = excluded.job_name,
			output = excluded.output, started_at = excluded.started_at, finished_at = excluded.finished_at, error = excluded.error`,
		s.RunID, s.NodeID, string(s.Status), s.JobName, string(out), s.Log, optMs(s.StartedAt), optMs(s.FinishedAt), s.Error)
	return err
}

func (r *Repo) AppendLog(ctx context.Context, runID, nodeID, text string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE run_steps SET log = substr(log || ?, -?) WHERE run_id = ? AND node_id = ?`, text, maxLog, runID, nodeID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return notFound("step", runID+"/"+nodeID)
	}
	return nil
}

func (r *Repo) PurgeLogs(ctx context.Context) error {
	for {
		res, err := r.db.ExecContext(ctx, `UPDATE run_steps SET log = ?1 WHERE rowid IN (
			SELECT s.rowid FROM run_steps s JOIN (
				SELECT id, status, ROW_NUMBER() OVER (PARTITION BY pipeline_id ORDER BY created_at DESC, rowid DESC) AS place FROM runs
			) old ON old.id = s.run_id
			WHERE old.place > ?2 AND old.status IN ('succeeded','failed','cancelled') AND s.log NOT IN ('', ?1) LIMIT ?3)`,
			removedLog, runsWithLogs, purgeBatch)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n < purgeBatch {
			return err
		}
	}
}

func (r *Repo) StepLog(ctx context.Context, runID, nodeID string) (string, error) {
	var log string
	err := r.db.QueryRowContext(ctx, `SELECT log FROM run_steps WHERE run_id = ? AND node_id = ?`, runID, nodeID).Scan(&log)
	if errors.Is(err, sql.ErrNoRows) {
		return "", notFound("step", runID+"/"+nodeID)
	}
	return log, err
}

const runCols = `id, pipeline_id, version, parent_run_id, parent_node, params, status, actor, created_at, started_at, finished_at, error`

type scanner interface{ Scan(...any) error }

func scanRun(s scanner) (Run, error) {
	var run Run
	var params string
	var created int64
	var started, finished sql.NullInt64
	err := s.Scan(&run.ID, &run.PipelineID, &run.Version, &run.ParentRunID, &run.ParentNode, &params, &run.Status, &run.Actor, &created, &started, &finished, &run.Error)
	if err != nil {
		return Run{}, err
	}
	run.CreatedAt, run.StartedAt, run.FinishedAt = unixMs(created), optTime(started), optTime(finished)
	run.Params = map[string]string{}
	return run, json.Unmarshal([]byte(params), &run.Params)
}

func (r *Repo) GetRun(ctx context.Context, id string) (Run, error) {
	run, err := scanRun(r.db.QueryRowContext(ctx, `SELECT `+runCols+` FROM runs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, notFound("run", id)
	}
	if err != nil {
		return Run{}, err
	}
	rows, err := r.db.QueryContext(ctx, `SELECT run_id, node_id, status, job_name, output, started_at, finished_at, error FROM run_steps WHERE run_id = ? ORDER BY rowid`, id)
	if err != nil {
		return Run{}, err
	}
	defer rows.Close()
	run.Steps = []Step{}
	for rows.Next() {
		var s Step
		var status, out string
		var started, finished sql.NullInt64
		if err := rows.Scan(&s.RunID, &s.NodeID, &status, &s.JobName, &out, &started, &finished, &s.Error); err != nil {
			return Run{}, err
		}
		s.Status, s.StartedAt, s.FinishedAt = StepState(status), optTime(started), optTime(finished)
		s.Output = map[string]string{}
		if err := json.Unmarshal([]byte(out), &s.Output); err != nil {
			return Run{}, err
		}
		run.Steps = append(run.Steps, s)
	}
	return run, rows.Err()
}

func (r *Repo) queryRuns(ctx context.Context, query string, args ...any) ([]Run, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

func (r *Repo) ListRuns(ctx context.Context, pipelineID string, limit int) ([]Run, error) {
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 500)
	return r.queryRuns(ctx, `SELECT `+runCols+` FROM runs WHERE (? = '' OR pipeline_id = ?) ORDER BY created_at DESC, rowid DESC LIMIT ?`, pipelineID, pipelineID, limit)
}

func (r *Repo) ActiveRuns(ctx context.Context) ([]Run, error) {
	return r.queryRuns(ctx, `SELECT `+runCols+` FROM runs WHERE status IN ('pending','running','waiting') ORDER BY created_at, rowid`)
}

func (r *Repo) ChildRun(ctx context.Context, parentRunID, node string) (Run, bool, error) {
	runs, err := r.queryRuns(ctx, `SELECT `+runCols+` FROM runs WHERE parent_run_id = ? AND parent_node = ? ORDER BY created_at DESC, rowid DESC LIMIT 1`, parentRunID, node)
	if err != nil || len(runs) == 0 {
		return Run{}, false, err
	}
	return runs[0], true, nil
}

func (r *Repo) AddRelease(ctx context.Context, rel Release, a Actor) error {
	if rel.At.IsZero() {
		rel.At = r.now()
	}
	promoted := map[string]any{"env": rel.Env, "version": rel.Version, "run": rel.RunID}
	return r.writeWithEvent(ctx, a, "release.promoted", rel.PipelineID, promoted, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO releases (pipeline_id, env, version, run_id, at) VALUES (?, ?, ?, ?, ?)`,
			rel.PipelineID, rel.Env, rel.Version, rel.RunID, ms(rel.At))
		return err
	})
}

func (r *Repo) queryReleases(ctx context.Context, query string, args ...any) ([]Release, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Release{}
	for rows.Next() {
		var rel Release
		var at int64
		if err := rows.Scan(&rel.PipelineID, &rel.Env, &rel.Version, &rel.RunID, &at); err != nil {
			return nil, err
		}
		rel.At = unixMs(at)
		out = append(out, rel)
	}
	return out, rows.Err()
}

func (r *Repo) Releases(ctx context.Context) ([]Release, error) {
	return r.queryReleases(ctx, `SELECT pipeline_id, env, version, run_id, at FROM releases r
		WHERE at = (SELECT MAX(at) FROM releases WHERE pipeline_id = r.pipeline_id AND env = r.env) ORDER BY pipeline_id, env`)
}

func (r *Repo) ReleaseHistory(ctx context.Context, pipelineID, env string, limit int) ([]Release, error) {
	if limit <= 0 {
		limit = 50
	}
	return r.queryReleases(ctx, `SELECT pipeline_id, env, version, run_id, at FROM releases WHERE pipeline_id = ? AND env = ? ORDER BY at DESC, rowid DESC LIMIT ?`, pipelineID, env, limit)
}
