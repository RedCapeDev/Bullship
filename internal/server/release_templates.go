package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/audit"
	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
)

const (
	planActive   = "active"
	planPaused   = "paused"
	planAwaiting = "awaiting_approval"
	planDone     = "completed"
	planRolled   = "rolled_back"

	releaseJob        = "release.advance"
	keptFinishedPlans = 20
	maxMilestones     = 50
)

const unfinishedPlans = `state IN ('active','paused','awaiting_approval')`

type ReleaseMilestone struct {
	Name         string      `json:"name"`
	Rules        []eval.Rule `json:"rules"`
	AdvanceAfter string      `json:"advance_after"`
}

type ReleaseTemplate struct {
	Key         string             `json:"key"`
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Milestones  []ReleaseMilestone `json:"milestones"`
}

type Safeguard struct {
	Endpoint string           `json:"endpoint,omitempty"`
	Filters  []eval.Condition `json:"filters"`
	Query    string           `json:"query,omitempty"`
	Op       string           `json:"op,omitempty"`
	Value    *float64         `json:"value,omitempty"`
	Rollback bool             `json:"rollback"`
}

type ReleasePlan struct {
	ID                 int64       `json:"id"`
	Template           string      `json:"template"`
	Project            string      `json:"project"`
	Flag               string      `json:"flag"`
	Env                string      `json:"env"`
	Current            int         `json:"current"`
	State              string      `json:"state"`
	Reason             string      `json:"reason"`
	Safeguards         []Safeguard `json:"safeguards"`
	StartedAt          time.Time   `json:"started_at"`
	MilestoneStartedAt time.Time   `json:"milestone_started_at"`
	PendingCR          *int64      `json:"pending_cr"`

	milestones []ReleaseMilestone
	base       store.State
	segments   map[string]string
	version    int64
	jobID      *int64
	tripped    bool
	startedBy  int64
}

type releaseView struct {
	ReleasePlan
	Milestones []ReleaseMilestone `json:"milestones"`
	Checks     []MetricCheck      `json:"checks,omitempty"`
}

func validateTemplate(t ReleaseTemplate) error {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{store.ErrInvalid}, args...)...)
	}
	if strings.TrimSpace(t.Name) == "" {
		return invalid("template name is required")
	}
	if len(t.Milestones) == 0 || len(t.Milestones) > maxMilestones {
		return invalid("a template needs 1 to %d milestones", maxMilestones)
	}
	for i, m := range t.Milestones {
		if strings.TrimSpace(m.Name) == "" {
			return invalid("milestone %d needs a name", i+1)
		}
		if len(m.Rules) == 0 {
			return invalid("milestone %s needs at least one rule", m.Name)
		}
		for _, rule := range m.Rules {
			if err := rule.Validate(); err != nil {
				return invalid("milestone %s: %v", m.Name, err)
			}
		}
		if m.AdvanceAfter != "" {
			if d, err := time.ParseDuration(m.AdvanceAfter); err != nil || d <= 0 {
				return invalid("milestone %s: advance_after must be a positive duration such as 30m or 24h", m.Name)
			}
		}
	}
	return nil
}

func checkNewMilestones(next, stored []ReleaseMilestone) error {
	var rules []eval.Rule
	for _, m := range stored {
		rules = append(rules, m.Rules...)
	}
	for _, m := range next {
		if err := eval.CheckNewRules(m.Rules, rules); err != nil {
			return fmt.Errorf("%w: milestone %s: %v", store.ErrInvalid, m.Name, err)
		}
	}
	return nil
}

func scanTemplate(row interface{ Scan(...any) error }) (ReleaseTemplate, error) {
	var t ReleaseTemplate
	var milestones string
	if err := row.Scan(&t.Key, &t.Name, &t.Description, &milestones); err != nil {
		return t, err
	}
	if err := json.Unmarshal([]byte(milestones), &t.Milestones); err != nil {
		return t, fmt.Errorf("release template %s milestones: %w", t.Key, err)
	}
	return t, nil
}

const templateColumns = `key,name,description,milestones`

func (a *App) listTemplates(ctx context.Context) ([]ReleaseTemplate, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT `+templateColumns+` FROM release_templates ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReleaseTemplate{}
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func loadTemplate(ctx context.Context, tx *sql.Tx, key string) (ReleaseTemplate, error) {
	t, err := scanTemplate(tx.QueryRowContext(ctx, `SELECT `+templateColumns+` FROM release_templates WHERE key=?`, key))
	if errors.Is(err, sql.ErrNoRows) {
		return t, fmt.Errorf("%w: release template %s", store.ErrNotFound, key)
	}
	return t, err
}

func templateState(ctx context.Context, tx *sql.Tx, key string) (json.RawMessage, error) {
	t, err := loadTemplate(ctx, tx, key)
	if errors.Is(err, store.ErrNotFound) {
		return json.RawMessage("null"), nil
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(t)
}

func (a *App) putTemplate(ctx context.Context, t ReleaseTemplate) error {
	if !store.ValidKey(t.Key) {
		return fmt.Errorf("%w: release template key %q", store.ErrInvalid, t.Key)
	}
	if err := validateTemplate(t); err != nil {
		return err
	}
	milestones, err := json.Marshal(t.Milestones)
	if err != nil {
		return err
	}
	return a.withTx(ctx, func(tx *sql.Tx) error {
		stored, err := loadTemplate(ctx, tx, t.Key)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err := checkNewMilestones(t.Milestones, stored.Milestones); err != nil {
			return err
		}
		before, err := templateState(ctx, tx, t.Key)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO release_templates(key,name,description,milestones) VALUES(?,?,?,?)
			ON CONFLICT(key) DO UPDATE SET name=excluded.name,description=excluded.description,milestones=excluded.milestones`,
			t.Key, t.Name, t.Description, string(milestones)); err != nil {
			return err
		}
		data, err := json.Marshal(t)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "release_template.put", Target: t.Key, Before: before, Data: data})
	})
}

func (a *App) deleteTemplate(ctx context.Context, key string) error {
	return a.withTx(ctx, func(tx *sql.Tx) error {
		before, err := templateState(ctx, tx, key)
		if err != nil {
			return err
		}
		if string(before) == "null" {
			return fmt.Errorf("%w: release template %s", store.ErrNotFound, key)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM release_templates WHERE key=?`, key); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "release_template.deleted", Target: key, Before: before})
	})
}

const planColumns = `id,template,project,flag,env,current_idx,state,reason,safeguards,milestones,base,segments,version,job_id,tripped,pending_cr,started_by,started_at,milestone_started_at`

func scanPlan(row interface{ Scan(...any) error }) (ReleasePlan, error) {
	var p ReleasePlan
	var safeguards, milestones, base, segments string
	var job, cr sql.NullInt64
	var started, milestoneStarted int64
	if err := row.Scan(&p.ID, &p.Template, &p.Project, &p.Flag, &p.Env, &p.Current, &p.State, &p.Reason, &safeguards, &milestones,
		&base, &segments, &p.version, &job, &p.tripped, &cr, &p.startedBy, &started, &milestoneStarted); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return p, fmt.Errorf("%w: release plan", store.ErrNotFound)
		}
		return p, err
	}
	for _, field := range []struct {
		raw string
		to  any
	}{{safeguards, &p.Safeguards}, {milestones, &p.milestones}, {base, &p.base}, {segments, &p.segments}} {
		if err := json.Unmarshal([]byte(field.raw), field.to); err != nil {
			return p, fmt.Errorf("release plan %d: %w", p.ID, err)
		}
	}
	if job.Valid {
		p.jobID = &job.Int64
	}
	if cr.Valid {
		p.PendingCR = &cr.Int64
	}
	p.StartedAt = time.UnixMilli(started).UTC()
	p.MilestoneStartedAt = time.UnixMilli(milestoneStarted).UTC()
	return p, nil
}

func loadPlan(ctx context.Context, tx *sql.Tx, id int64) (ReleasePlan, error) {
	return scanPlan(tx.QueryRowContext(ctx, `SELECT `+planColumns+` FROM release_plans WHERE id=?`, id))
}

func savePlan(ctx context.Context, tx *sql.Tx, p *ReleasePlan) error {
	_, err := tx.ExecContext(ctx, `UPDATE release_plans SET current_idx=?,state=?,reason=?,version=?,job_id=?,tripped=?,pending_cr=?,milestone_started_at=? WHERE id=?`,
		p.Current, p.State, p.Reason, p.version, p.jobID, p.tripped, p.PendingCR, p.MilestoneStartedAt.UnixMilli(), p.ID)
	return err
}

func recordRelease(ctx context.Context, tx *sql.Tx, event string, p *ReleasePlan) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Type: event, Project: p.Project, Env: p.Env, Flag: p.Flag, Data: data})
}

func finishStep(ctx context.Context, tx *sql.Tx, event string, p *ReleasePlan) error {
	if err := savePlan(ctx, tx, p); err != nil {
		return err
	}
	return recordRelease(ctx, tx, event, p)
}

func stateVersion(ctx context.Context, tx *sql.Tx, flag, env string) (int64, error) {
	var version int64
	err := tx.QueryRowContext(ctx, `SELECT coalesce(
		(SELECT version FROM flag_env WHERE flag_key=? AND env_key=?),
		-1-coalesce((SELECT version FROM flag_env_versions WHERE flag_key=? AND env_key=?),0))`,
		flag, env, flag, env).Scan(&version)
	return version, err
}

func (p *ReleasePlan) milestoneState(idx int) store.State {
	return store.State{Enabled: true, Default: p.base.Default, Rules: p.milestones[idx].Rules}
}

func (a *App) unchanged(ctx context.Context, tx *sql.Tx, p *ReleasePlan) error {
	if project, ok := a.store.FlagProject(p.Flag); !ok || project != p.Project || !a.store.HasEnv(p.Env) {
		return fmt.Errorf("%w: the flag or environment of this release is gone", store.ErrConflict)
	}
	version, err := stateVersion(ctx, tx, p.Flag, p.Env)
	if err != nil {
		return err
	}
	if version != p.version {
		return fmt.Errorf("%w: the flag state was changed outside this release; stop the release to keep that change", store.ErrConflict)
	}
	return nil
}

func (a *App) segmentsOf(states ...store.State) (map[string]string, error) {
	changes := make([]Change, len(states))
	for i := range states {
		changes[i] = Change{Payload: &states[i]}
	}
	return a.store.SegmentHashes(changes)
}

func (p *ReleasePlan) milestoneStates() []store.State {
	states := make([]store.State, len(p.milestones))
	for i := range p.milestones {
		states[i] = p.milestoneState(i)
	}
	return states
}

func (a *App) segmentsUnchanged(p *ReleasePlan, states ...store.State) error {
	current, err := a.segmentsOf(states...)
	if err != nil {
		return err
	}
	for key, hash := range current {
		if p.segments[key] != hash {
			return fmt.Errorf("%w: segment %s changed since this release started", store.ErrConflict, key)
		}
	}
	return nil
}

func (a *App) canMoveForward(ctx context.Context, tx *sql.Tx, p *ReleasePlan) error {
	if err := a.unchanged(ctx, tx, p); err != nil {
		return err
	}
	return a.segmentsUnchanged(p, p.milestoneStates()...)
}

func (a *App) cancelTimer(ctx context.Context, tx *sql.Tx, p *ReleasePlan) error {
	if p.jobID == nil {
		return nil
	}
	err := a.sched.Cancel(ctx, tx, *p.jobID)
	p.jobID = nil
	if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

func (a *App) armTimer(ctx context.Context, tx *sql.Tx, p *ReleasePlan) error {
	if err := a.cancelTimer(ctx, tx, p); err != nil {
		return err
	}
	after := p.milestones[p.Current].AdvanceAfter
	if after == "" {
		return nil
	}
	d, err := time.ParseDuration(after)
	if err != nil {
		return err
	}
	id, err := a.sched.Schedule(ctx, tx, releaseJob, fmt.Sprintf("%d:%d", p.ID, p.Current), a.now().Add(d))
	if err != nil {
		return err
	}
	p.jobID = &id
	return nil
}

func (a *App) applyMilestone(ctx context.Context, tx *sql.Tx, p *ReleasePlan, idx int, event string) error {
	st := p.milestoneState(idx)
	p.Reason, p.tripped = "", false
	if a.store.CRRequired(p.Project, p.Env) {
		cr, err := a.CreateChangeRequest(ctx, tx, ChangeRequest{
			Project: p.Project, Env: p.Env, State: "in_review",
			Title:   fmt.Sprintf("Release %s: %s", p.Flag, p.milestones[idx].Name),
			Changes: []Change{{Op: "set_state", Flag: p.Flag, Payload: &st}},
		})
		if err != nil {
			return err
		}
		if err := a.cancelTimer(ctx, tx, p); err != nil {
			return err
		}
		p.Current, p.State, p.PendingCR = idx, planAwaiting, &cr.ID
		return finishStep(ctx, tx, event, p)
	}
	if err := a.store.PutStateTx(ctx, tx, p.Env, p.Flag, st); err != nil {
		return err
	}
	version, err := stateVersion(ctx, tx, p.Flag, p.Env)
	if err != nil {
		return err
	}
	p.Current, p.State, p.version, p.MilestoneStartedAt = idx, planActive, version, a.now().UTC()
	if err := a.armTimer(ctx, tx, p); err != nil {
		return err
	}
	return finishStep(ctx, tx, event, p)
}

func (a *App) advancePlan(ctx context.Context, tx *sql.Tx, p *ReleasePlan) error {
	if p.Current >= len(p.milestones)-1 {
		if err := a.cancelTimer(ctx, tx, p); err != nil {
			return err
		}
		p.State, p.Reason = planDone, ""
		return finishStep(ctx, tx, "release.completed", p)
	}
	if err := a.canMoveForward(ctx, tx, p); err != nil {
		return err
	}
	return a.applyMilestone(ctx, tx, p, p.Current+1, "release.advanced")
}

func (a *App) rollbackPlan(ctx context.Context, tx *sql.Tx, p *ReleasePlan) error {
	if err := a.unchanged(ctx, tx, p); err != nil {
		return err
	}
	st := p.base
	if p.Current > 0 {
		st = p.milestoneState(p.Current - 1)
	}
	if a.store.CRRequired(p.Project, p.Env) {
		if err := a.segmentsUnchanged(p, st); err != nil {
			return fmt.Errorf("%w; stop the release and use a change request", err)
		}
	}
	if err := a.store.PutStateTx(withCRBypass(ctx), tx, p.Env, p.Flag, st); err != nil {
		return err
	}
	version, err := stateVersion(ctx, tx, p.Flag, p.Env)
	if err != nil {
		return err
	}
	if err := a.cancelTimer(ctx, tx, p); err != nil {
		return err
	}
	p.Current, p.State, p.version = max(p.Current-1, 0), planRolled, version
	return finishStep(ctx, tx, "release.rolled_back", p)
}

func (a *App) pausePlan(ctx context.Context, tx *sql.Tx, p *ReleasePlan, reason string) error {
	if err := a.cancelTimer(ctx, tx, p); err != nil {
		return err
	}
	p.State, p.Reason = planPaused, reason
	return finishStep(ctx, tx, "release.paused", p)
}

func refused(err error) bool {
	return errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrInvalid) || errors.Is(err, store.ErrNotFound)
}

func (a *App) releaseAdvanceJob(ctx context.Context, tx *sql.Tx, ref string) error {
	rawID, rawIdx, _ := strings.Cut(ref, ":")
	id, idErr := strconv.ParseInt(rawID, 10, 64)
	idx, idxErr := strconv.Atoi(rawIdx)
	if idErr != nil || idxErr != nil {
		return fmt.Errorf("%w: invalid release job reference %q", store.ErrInvalid, ref)
	}
	p, err := loadPlan(ctx, tx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.State != planActive || p.Current != idx {
		return nil
	}
	p.jobID = nil
	ctx = auth.WithPrincipal(ctx, auth.Principal{Kind: "user", UserID: p.startedBy})
	err = a.advancePlan(ctx, tx, &p)
	if refused(err) {
		if pauseErr := a.pausePlan(ctx, tx, &p, err.Error()); pauseErr != nil {
			return pauseErr
		}
		return fmt.Errorf("%w: release plan %d paused: %v", store.ErrOutcomeStored, id, err)
	}
	return err
}

func releaseActionAllowed(state, action string) bool {
	switch action {
	case "advance", "pause":
		return state == planActive
	case "resume":
		return state == planPaused
	case "rollback", "stop":
		return state == planActive || state == planPaused
	}
	return false
}

func latestPlan(ctx context.Context, tx *sql.Tx, env, flag, project string) (ReleasePlan, error) {
	return scanPlan(tx.QueryRowContext(ctx, `SELECT `+planColumns+` FROM release_plans WHERE flag=? AND env=? AND project=? ORDER BY id DESC LIMIT 1`, flag, env, project))
}

func (a *App) releaseAction(ctx context.Context, env, flag, project, action string) (ReleasePlan, error) {
	var p ReleasePlan
	err := a.withTx(ctx, func(tx *sql.Tx) error {
		var err error
		if p, err = latestPlan(ctx, tx, env, flag, project); err != nil {
			return err
		}
		if !releaseActionAllowed(p.State, action) {
			return fmt.Errorf("%w: cannot %s a release that is %s", store.ErrConflict, action, p.State)
		}
		switch action {
		case "advance":
			return a.advancePlan(ctx, tx, &p)
		case "pause":
			return a.pausePlan(ctx, tx, &p, "")
		case "resume":
			if err := a.canMoveForward(ctx, tx, &p); err != nil {
				return err
			}
			p.State, p.Reason = planActive, ""
			if err := a.armTimer(ctx, tx, &p); err != nil {
				return err
			}
			p.MilestoneStartedAt = a.now().UTC()
			return finishStep(ctx, tx, "release.resumed", &p)
		case "rollback":
			p.Reason = ""
			return a.rollbackPlan(ctx, tx, &p)
		}
		if err := a.cancelTimer(ctx, tx, &p); err != nil {
			return err
		}
		p.State, p.Reason = planRolled, "stopped; the flag state was left unchanged"
		return finishStep(ctx, tx, "release.rolled_back", &p)
	})
	return p, err
}

func (a *App) startRelease(ctx context.Context, env, flag, project, template string, safeguards []Safeguard) (ReleasePlan, error) {
	if safeguards == nil {
		safeguards = []Safeguard{}
	}
	principal, _ := auth.PrincipalFrom(ctx)
	if err := a.checkSafeguards(principal, safeguards); err != nil {
		return ReleasePlan{}, err
	}
	now := a.now().UTC()
	p := ReleasePlan{Template: template, Project: project, Flag: flag, Env: env, State: planActive,
		Safeguards: safeguards, StartedAt: now, MilestoneStartedAt: now, startedBy: principal.UserID}
	err := a.withTx(ctx, func(tx *sql.Tx) error {
		t, err := loadTemplate(ctx, tx, template)
		if err != nil {
			return err
		}
		if current, ok := a.store.FlagProject(flag); !ok || current != project {
			return fmt.Errorf("%w: flag %s in project %s", store.ErrNotFound, flag, project)
		}
		base, ok := a.store.StateOf(env, flag)
		if !ok {
			return fmt.Errorf("%w: environment %s", store.ErrNotFound, env)
		}
		p.milestones, p.base = t.Milestones, base
		for _, m := range t.Milestones {
			if err := a.store.ValidateState(project, store.State{Rules: m.Rules}); err != nil {
				return fmt.Errorf("%w: milestone %s", err, m.Name)
			}
		}
		for _, s := range safeguards {
			if s.Endpoint == "" {
				continue
			}
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM signal_endpoints WHERE key=?`, s.Endpoint).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return fmt.Errorf("%w: unknown signal endpoint %q", store.ErrInvalid, s.Endpoint)
			}
		}
		var unfinished int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM release_plans WHERE flag=? AND env=? AND `+unfinishedPlans, flag, env).Scan(&unfinished); err != nil {
			return err
		}
		if unfinished > 0 {
			return fmt.Errorf("%w: %s already has an unfinished release in %s", store.ErrConflict, flag, env)
		}
		if key, ok := a.store.RunningExperiment(env, flag); ok {
			return fmt.Errorf("%w: experiment %s is running on %s in %s", store.ErrConflict, key, flag, env)
		}
		if p.segments, err = a.segmentsOf(append(p.milestoneStates(), p.base)...); err != nil {
			return err
		}
		if p.version, err = stateVersion(ctx, tx, flag, env); err != nil {
			return err
		}
		encoded := make([][]byte, 4)
		for i, v := range []any{p.Safeguards, p.milestones, p.base, p.segments} {
			if encoded[i], err = json.Marshal(v); err != nil {
				return err
			}
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO release_plans(template,project,flag,env,current_idx,state,reason,safeguards,milestones,base,segments,version,tripped,started_by,started_at,milestone_started_at)
			VALUES(?,?,?,?,0,?,'',?,?,?,?,?,0,?,?,?)`, template, project, flag, env, p.State,
			string(encoded[0]), string(encoded[1]), string(encoded[2]), string(encoded[3]), p.version, p.startedBy, now.UnixMilli(), now.UnixMilli())
		if err != nil {
			return err
		}
		if p.ID, err = result.LastInsertId(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM release_plans WHERE flag=?1 AND env=?2 AND state IN ('completed','rolled_back') AND id NOT IN
			(SELECT id FROM release_plans WHERE flag=?1 AND env=?2 ORDER BY id DESC LIMIT ?3)`, flag, env, keptFinishedPlans); err != nil {
			return err
		}
		return a.applyMilestone(ctx, tx, &p, 0, "release.started")
	})
	return p, err
}

func (a *App) currentPlan(ctx context.Context, env, flag string) (releaseView, error) {
	project, _ := a.store.FlagProject(flag)
	p, err := scanPlan(a.db.QueryRowContext(ctx, `SELECT `+planColumns+` FROM release_plans
		WHERE flag=? AND env=? AND (?='' OR project=?) ORDER BY id DESC LIMIT 1`, flag, env, project, project))
	if err != nil {
		return releaseView{}, err
	}
	return releaseView{ReleasePlan: p, Milestones: p.milestones, Checks: a.metricChecks(p)}, nil
}

func matchingSafeguard(safeguards []Safeguard, endpoint string, payload map[string]any) (matched, rollback bool) {
	for _, s := range safeguards {
		if s.Endpoint == endpoint && filtersMatch(s.Filters, payload) {
			matched = true
			rollback = rollback || s.Rollback
		}
	}
	return matched, rollback
}

func (a *App) unfinishedPlanList(ctx context.Context) ([]ReleasePlan, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT `+planColumns+` FROM release_plans WHERE `+unfinishedPlans+` ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReleasePlan
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (a *App) releaseSafeguard(ctx context.Context, endpoint string, payload map[string]any) {
	ctx = audit.WithActor(ctx, audit.Actor{Type: "safeguard", ID: endpoint, Name: endpoint})
	plans, err := a.unfinishedPlanList(ctx)
	if err != nil {
		slog.Error("load release plans", "endpoint", endpoint, "err", err)
		return
	}
	for _, candidate := range plans {
		matched, rollback := matchingSafeguard(candidate.Safeguards, endpoint, payload)
		if !matched {
			continue
		}
		reason := "safeguard signal from " + endpoint
		if err := a.tripPlan(ctx, candidate.ID, reason, reason, rollback, nil); err != nil {
			slog.Error("release safeguard", "plan", candidate.ID, "endpoint", endpoint, "err", err)
		}
	}
}

func (a *App) tripPlan(ctx context.Context, id int64, source, reason string, rollback bool, current func(ReleasePlan) bool) error {
	return a.withTx(ctx, func(tx *sql.Tx) error {
		p, err := loadPlan(ctx, tx, id)
		if err != nil {
			return err
		}
		if current != nil && !current(p) {
			return nil
		}
		switch {
		case p.State == planAwaiting:
			if p.tripped {
				return nil
			}
			p.tripped, p.Reason = true, reason
			return savePlan(ctx, tx, &p)
		case (p.State == planActive || p.State == planPaused) && rollback:
			previous := p.Reason
			p.Reason = reason
			err := a.rollbackPlan(ctx, tx, &p)
			if !refused(err) {
				return err
			}
			refusal := "; rollback refused: " + err.Error()
			failure := reason + refusal
			if p.State == planPaused && strings.HasPrefix(previous, source) && strings.HasSuffix(previous, refusal) {
				return nil
			}
			return a.pausePlan(ctx, tx, &p, failure)
		case p.State == planActive:
			return a.pausePlan(ctx, tx, &p, reason)
		}
		return nil
	})
}

func sameState(a, b store.State) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && string(x) == string(y)
}

func (a *App) releaseCRDone(ctx context.Context, tx *sql.Tx, cr ChangeRequest) {
	if err := a.finishReleaseCR(ctx, tx, cr); err != nil {
		slog.Error("release change request outcome", "change_request", cr.ID, "err", err)
	}
}

func (a *App) finishReleaseCR(ctx context.Context, tx *sql.Tx, cr ChangeRequest) error {
	p, err := scanPlan(tx.QueryRowContext(ctx, `SELECT `+planColumns+` FROM release_plans WHERE pending_cr=? AND state=?`, cr.ID, planAwaiting))
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	p.PendingCR = nil
	if cr.State != "applied" {
		p.Reason = fmt.Sprintf("change request %d ended as %s", cr.ID, cr.State)
		if p.Current == 0 {
			p.State = planRolled
			return finishStep(ctx, tx, "release.rolled_back", &p)
		}
		p.Current--
		return a.pausePlan(ctx, tx, &p, p.Reason)
	}
	if len(cr.Changes) != 1 || cr.Changes[0].Op != "set_state" || cr.Changes[0].Flag != p.Flag ||
		cr.Changes[0].Payload == nil || !sameState(*cr.Changes[0].Payload, p.milestoneState(p.Current)) {
		p.Current = max(p.Current-1, 0)
		return a.pausePlan(ctx, tx, &p, fmt.Sprintf("change request %d was edited and no longer matches the milestone", cr.ID))
	}
	if p.version, err = stateVersion(ctx, tx, p.Flag, p.Env); err != nil {
		return err
	}
	p.MilestoneStartedAt = a.now().UTC()
	if p.tripped {
		p.tripped = false
		return a.pausePlan(ctx, tx, &p, p.Reason)
	}
	p.State, p.Reason = planActive, ""
	if err := a.armTimer(ctx, tx, &p); err != nil {
		return err
	}
	return finishStep(ctx, tx, "release.advanced", &p)
}

func (a *App) releaseTemplateRoutes(mux *http.ServeMux) {
	authenticated := a.require()
	admin := func(next http.HandlerFunc) http.Handler {
		return authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p, _ := auth.PrincipalFrom(r.Context()); !isAdmin(p) {
				reply(w, nil, fmt.Errorf("%w: admin required", auth.ErrForbidden))
				return
			}
			next(w, r)
		}))
	}
	mux.Handle("GET /api/release-templates", authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out, err := a.listTemplates(r.Context())
		reply(w, out, err)
	})))
	mux.Handle("PUT /api/release-templates/{key}", admin(func(w http.ResponseWriter, r *http.Request) {
		var t ReleaseTemplate
		if err := decode(w, r, &t); err != nil {
			reply(w, nil, err)
			return
		}
		t.Key = r.PathValue("key")
		reply(w, t, a.putTemplate(r.Context(), t))
	}))
	mux.Handle("DELETE /api/release-templates/{key}", admin(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, a.deleteTemplate(r.Context(), r.PathValue("key")))
	}))

	target := func(r *http.Request, write bool) (env, flag, project string, err error) {
		env, flag = r.PathValue("env"), r.PathValue("key")
		project, ok := a.store.FlagProject(flag)
		if !ok || !a.store.HasEnv(env) {
			return env, flag, project, fmt.Errorf("%w: flag %s in environment %s", store.ErrNotFound, flag, env)
		}
		if write {
			return env, flag, project, a.authorize(r, auth.PermStateWrite, project, env)
		}
		return env, flag, project, a.requireVisible(r, project)
	}
	mux.Handle("GET /api/environments/{env}/flags/{key}/release", authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env, flag, _, err := target(r, false)
		if err != nil {
			reply(w, nil, err)
			return
		}
		view, err := a.currentPlan(r.Context(), env, flag)
		reply(w, view, err)
	})))
	mux.Handle("POST /api/environments/{env}/flags/{key}/release", authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env, flag, project, err := target(r, true)
		if err != nil {
			reply(w, nil, err)
			return
		}
		var body struct {
			Template   string      `json:"template"`
			Safeguards []Safeguard `json:"safeguards"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		p, err := a.startRelease(r.Context(), env, flag, project, body.Template, body.Safeguards)
		reply(w, p, err)
	})))
	action := func(name func(*http.Request) string) http.Handler {
		return authenticated(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			env, flag, project, err := target(r, true)
			if err != nil {
				reply(w, nil, err)
				return
			}
			verb := name(r)
			if verb != "stop" && verb != "advance" && verb != "pause" && verb != "resume" && verb != "rollback" || verb == "stop" && r.Method != http.MethodDelete {
				reply(w, nil, fmt.Errorf("%w: unknown release action %s", store.ErrNotFound, verb))
				return
			}
			p, err := a.releaseAction(r.Context(), env, flag, project, verb)
			reply(w, p, err)
		}))
	}
	mux.Handle("POST /api/environments/{env}/flags/{key}/release/{action}", action(func(r *http.Request) string { return r.PathValue("action") }))
	mux.Handle("DELETE /api/environments/{env}/flags/{key}/release", action(func(*http.Request) string { return "stop" }))
}
