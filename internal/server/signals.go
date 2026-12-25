package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	maxSignalBody     = 64 << 10
	keptSignals       = 100
	listedRuns        = 100
	maxCooldown       = 365 * 24 * 60 * 60
	signalTokenPrefix = "bs_sig_"
	maxOldToken       = 7 * 24 * time.Hour
)

const (
	actionEnable  = "enable_flag"
	actionDisable = "disable_flag"
)

type SignalEndpoint struct {
	Key       string    `json:"key"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`

	OldTokenUntil *time.Time `json:"old_token_until,omitempty"`
}

type SignalRecord struct {
	ID         int64           `json:"id"`
	ReceivedAt time.Time       `json:"received_at"`
	Payload    json.RawMessage `json:"payload"`
}

type Action struct {
	Type    string `json:"type"`
	Project string `json:"project"`
	Env     string `json:"env"`
	Flag    string `json:"flag"`
}

type ActionSet struct {
	Key              string           `json:"key"`
	Name             string           `json:"name"`
	Endpoint         string           `json:"endpoint"`
	Filters          []eval.Condition `json:"filters"`
	Actions          []Action         `json:"actions"`
	ServiceAccountID int64            `json:"service_account_id"`
	CooldownSeconds  int              `json:"cooldown_seconds"`
	Enabled          bool             `json:"enabled"`
	LastFiredAt      *time.Time       `json:"last_fired_at"`
}

type ActionProblem struct {
	Action Action `json:"action"`
	Error  string `json:"error"`
}

type ActionSetView struct {
	ActionSet
	Problems []ActionProblem `json:"problems"`
}

type FilterCheck struct {
	eval.Condition
	Matches bool `json:"matches"`
}

type ActionSetCheck struct {
	Matches  bool            `json:"matches"`
	Filters  []FilterCheck   `json:"filters"`
	Problems []ActionProblem `json:"problems"`
}

type ActionResult struct {
	Action  Action `json:"action"`
	Changed bool   `json:"changed"`
	Error   string `json:"error,omitempty"`
}

type ActionRun struct {
	ID        int64          `json:"id"`
	ActionSet string         `json:"action_set"`
	At        time.Time      `json:"at"`
	SignalID  int64          `json:"signal_id"`
	Status    string         `json:"status"`
	Results   []ActionResult `json:"results"`
}

func flatten(v any) map[string]any {
	out := map[string]any{}
	var walk func(path []string, v any)
	walk = func(path []string, v any) {
		switch node := v.(type) {
		case map[string]any:
			for k, child := range node {
				walk(append(path, k), child)
			}
		case []any:
			for i, child := range node {
				walk(append(path, strconv.Itoa(i)), child)
			}
		default:
			if len(path) > 0 {
				out[strings.Join(path, ".")] = node
			}
		}
	}
	walk(nil, v)
	return out
}

func filtersMatch(filters []eval.Condition, payload map[string]any) bool {
	flag := eval.Flag{
		Enabled: true,
		Default: json.RawMessage(`false`),
		Rules:   []eval.Rule{{Conditions: filters, Value: json.RawMessage(`true`)}},
	}
	value, _ := flag.Evaluate(flatten(payload))
	return string(value) == "true"
}

func isAdmin(p auth.Principal) bool {
	return auth.IsRootAdmin(p)
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (a *App) OnSignal(fn func(ctx context.Context, endpoint string, payload map[string]any)) {
	a.sigMu.Lock()
	defer a.sigMu.Unlock()
	a.sigHooks = append(a.sigHooks, fn)
}

func (a *App) signalHooks() []func(context.Context, string, map[string]any) {
	a.sigMu.Lock()
	defer a.sigMu.Unlock()
	return append([]func(context.Context, string, map[string]any){}, a.sigHooks...)
}

func (a *App) PutSignalEndpoint(ctx context.Context, e SignalEndpoint) (string, error) {
	if !store.ValidKey(e.Key) {
		return "", fmt.Errorf("%w: signal endpoint key %q", store.ErrInvalid, e.Key)
	}
	if e.Name == "" {
		e.Name = e.Key
	}
	random, err := randomHex(32)
	if err != nil {
		return "", err
	}
	token := signalTokenPrefix + random
	err = a.withTx(ctx, func(tx *sql.Tx) error {
		before := json.RawMessage("null")
		var oldName string
		err := tx.QueryRowContext(ctx, `SELECT name FROM signal_endpoints WHERE key=?`, e.Key).Scan(&oldName)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if _, err := tx.ExecContext(ctx, `INSERT INTO signal_endpoints(key,name,token_hash,created_at) VALUES(?,?,?,?)`,
				e.Key, e.Name, hashToken(token), a.now().UnixMilli()); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			token = ""
			if before, err = endpointState(e.Key, oldName); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE signal_endpoints SET name=? WHERE key=?`, e.Name, e.Key); err != nil {
				return err
			}
		}
		data, err := endpointState(e.Key, e.Name)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "signal_endpoint.put", Target: e.Key, Before: before, Data: data})
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

func (a *App) RotateSignalToken(ctx context.Context, key string, keepOld time.Duration) (string, error) {
	if keepOld < 0 || keepOld > maxOldToken {
		return "", fmt.Errorf("%w: keep_old_seconds must be from 0 to %d", store.ErrInvalid, int(maxOldToken.Seconds()))
	}
	random, err := randomHex(32)
	if err != nil {
		return "", err
	}
	token := signalTokenPrefix + random
	var until *time.Time
	if keepOld > 0 {
		end := a.now().Add(keepOld).UTC().Truncate(time.Millisecond)
		until = &end
	}
	err = a.withTx(ctx, func(tx *sql.Tx) error {
		var name, current string
		err := tx.QueryRowContext(ctx, `SELECT name,token_hash FROM signal_endpoints WHERE key=?`, key).Scan(&name, &current)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: signal endpoint %s", store.ErrNotFound, key)
		}
		if err != nil {
			return err
		}
		var oldHash string
		var oldUntil sql.NullInt64
		if until != nil {
			oldHash, oldUntil = current, sql.NullInt64{Int64: until.UnixMilli(), Valid: true}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE signal_endpoints SET token_hash=?,old_token_hash=?,old_token_until=? WHERE key=?`,
			hashToken(token), oldHash, oldUntil, key); err != nil {
			return err
		}
		data, err := json.Marshal(map[string]any{"key": key, "name": name, "old_token_until": until})
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "signal_endpoint.rotated", Target: key, Data: data})
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

func endpointState(key, name string) (json.RawMessage, error) {
	return json.Marshal(map[string]string{"key": key, "name": name})
}

func (a *App) DeleteSignalEndpoint(ctx context.Context, key string) error {
	return a.withTx(ctx, func(tx *sql.Tx) error {
		var name string
		if err := tx.QueryRowContext(ctx, `SELECT name FROM signal_endpoints WHERE key=?`, key).Scan(&name); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: signal endpoint %s", store.ErrNotFound, key)
			}
			return err
		}
		var used int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM action_sets WHERE endpoint=?`, key).Scan(&used); err != nil {
			return err
		}
		if used > 0 {
			return fmt.Errorf("%w: signal endpoint %s is used by %d action sets", store.ErrConflict, key, used)
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(DISTINCT p.id) FROM release_plans p, json_each(p.safeguards) g
			WHERE p.state IN ('active','paused','awaiting_approval') AND json_extract(g.value,'$.endpoint')=?`, key).Scan(&used); err != nil {
			return err
		}
		if used > 0 {
			return fmt.Errorf("%w: signal endpoint %s is a safeguard of %d unfinished release plans", store.ErrConflict, key, used)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM signals WHERE endpoint=?`, key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM signal_endpoints WHERE key=?`, key); err != nil {
			return err
		}
		before, err := endpointState(key, name)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "signal_endpoint.deleted", Target: key, Before: before})
	})
}

func (a *App) SignalEndpoints() ([]SignalEndpoint, error) {
	rows, err := a.db.Query(`SELECT key,name,created_at,old_token_until FROM signal_endpoints ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SignalEndpoint{}
	for rows.Next() {
		var e SignalEndpoint
		var created int64
		var until sql.NullInt64
		if err := rows.Scan(&e.Key, &e.Name, &created, &until); err != nil {
			return nil, err
		}
		e.CreatedAt, e.OldTokenUntil = time.UnixMilli(created).UTC(), a.stillAhead(until)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (a *App) signalEndpoint(key string) (SignalEndpoint, error) {
	e := SignalEndpoint{Key: key}
	var created int64
	var until sql.NullInt64
	err := a.db.QueryRow(`SELECT name,created_at,old_token_until FROM signal_endpoints WHERE key=?`, key).Scan(&e.Name, &created, &until)
	if errors.Is(err, sql.ErrNoRows) {
		return e, fmt.Errorf("%w: signal endpoint %s", store.ErrNotFound, key)
	}
	e.CreatedAt, e.OldTokenUntil = time.UnixMilli(created).UTC(), a.stillAhead(until)
	return e, err
}

func (a *App) stillAhead(at sql.NullInt64) *time.Time {
	if t := timeFrom(at); t != nil && a.now().Before(*t) {
		return t
	}
	return nil
}

func (a *App) Signals(endpoint string, limit int) ([]SignalRecord, error) {
	if _, err := a.signalEndpoint(endpoint); err != nil {
		return nil, err
	}
	rows, err := a.db.Query(`SELECT id,received_at,payload FROM signals WHERE endpoint=? ORDER BY id DESC LIMIT ?`,
		endpoint, min(max(limit, 1), keptSignals))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SignalRecord{}
	for rows.Next() {
		var s SignalRecord
		var received int64
		var payload string
		if err := rows.Scan(&s.ID, &received, &payload); err != nil {
			return nil, err
		}
		s.ReceivedAt, s.Payload = time.UnixMilli(received).UTC(), json.RawMessage(payload)
		out = append(out, s)
	}
	return out, rows.Err()
}

func (a *App) recordSignal(ctx context.Context, endpoint string, raw []byte) (int64, error) {
	var id int64
	err := a.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO signals(endpoint,received_at,payload)
			SELECT key,?,? FROM signal_endpoints WHERE key=?`, a.now().UnixMilli(), string(raw), endpoint)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, errSignalToken)
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM signals WHERE endpoint=? AND id <=
			(SELECT id FROM signals WHERE endpoint=? ORDER BY id DESC LIMIT 1 OFFSET ?)`, endpoint, endpoint, keptSignals)
		return err
	})
	return id, err
}

var errSignalToken = fmt.Errorf("%w: invalid signal token", auth.ErrUnauthorized)

func (a *App) endpointTokenOK(key, token string) (bool, error) {
	current := hashToken("")
	var old string
	var until sql.NullInt64
	err := a.db.QueryRow(`SELECT token_hash,old_token_hash,old_token_until FROM signal_endpoints WHERE key=?`, key).Scan(&current, &old, &until)
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	sent := []byte(hashToken(token))
	isCurrent := subtle.ConstantTimeCompare([]byte(current), sent) == 1
	isOld := subtle.ConstantTimeCompare([]byte(old), sent) == 1 && a.stillAhead(until) != nil
	return found && (isCurrent || isOld), nil
}

func (a *App) receiveSignal(w http.ResponseWriter, r *http.Request) {
	endpoint := r.PathValue("endpoint")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		reply(w, nil, errSignalToken)
		return
	}
	valid, err := a.endpointTokenOK(endpoint, token)
	if err != nil {
		reply(w, nil, err)
		return
	}
	if !valid {
		reply(w, nil, errSignalToken)
		return
	}
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(30 * time.Second))
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxSignalBody))
	rc.SetReadDeadline(time.Time{})
	if err != nil {
		reply(w, nil, fmt.Errorf("%w: %v", store.ErrInvalid, err))
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		reply(w, nil, fmt.Errorf("%w: the body must be a JSON object", store.ErrInvalid))
		return
	}
	ctx := context.WithoutCancel(r.Context())
	id, err := a.recordSignal(ctx, endpoint, raw)
	if err != nil {
		reply(w, nil, err)
		return
	}
	fired := a.runActionSets(ctx, endpoint, id, payload)
	for _, hook := range a.signalHooks() {
		hook(ctx, endpoint, payload)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(struct {
		Signal int64    `json:"signal"`
		Fired  []string `json:"fired"`
	}{id, fired})
}

func (a *App) servicePrincipal(id int64) (auth.Principal, bool) {
	sa, ok := a.authz.ServiceAccount(id)
	if !ok {
		return auth.Principal{}, false
	}
	return auth.Principal{
		Kind: "service_account", ID: strconv.FormatInt(sa.ID, 10), Name: sa.Name,
		ServiceAccountID: sa.ID, RootRole: sa.RootRole,
	}, true
}

func validateFilters(filters, stored []eval.Condition) error {
	if err := eval.CheckNewConditions(filters, stored); err != nil {
		return fmt.Errorf("%w: filter: %v", store.ErrInvalid, err)
	}
	return nil
}

func (a *App) validateActionSet(s ActionSet) error {
	if !store.ValidKey(s.Key) {
		return fmt.Errorf("%w: action set key %q", store.ErrInvalid, s.Key)
	}
	if s.CooldownSeconds < 0 || s.CooldownSeconds > maxCooldown {
		return fmt.Errorf("%w: cooldown_seconds must be from 0 to %d", store.ErrInvalid, maxCooldown)
	}
	if len(s.Actions) == 0 {
		return fmt.Errorf("%w: at least one action is required", store.ErrInvalid)
	}
	principal, ok := a.servicePrincipal(s.ServiceAccountID)
	if !ok && s.Enabled {
		return fmt.Errorf("%w: unknown service account %d", store.ErrInvalid, s.ServiceAccountID)
	}
	for _, ac := range s.Actions {
		if ac.Type != actionEnable && ac.Type != actionDisable {
			return fmt.Errorf("%w: action type %q", store.ErrInvalid, ac.Type)
		}
		if ac.Project == "" || ac.Env == "" || ac.Flag == "" {
			return fmt.Errorf("%w: every action needs a project, an environment and a flag", store.ErrInvalid)
		}
		if !s.Enabled {
			continue
		}
		if err := a.authz.Authorize(principal, auth.PermStateWrite, ac.Project, ac.Env); err != nil {
			return fmt.Errorf("%w: the service account may not write %s/%s: %v", store.ErrInvalid, ac.Project, ac.Env, err)
		}
	}
	return nil
}

const actionSetColumns = `key,name,endpoint,filters,actions,service_account_id,cooldown_seconds,enabled,last_fired_at`

func scanActionSet(row interface{ Scan(...any) error }) (ActionSet, error) {
	var s ActionSet
	var filters, actions string
	var fired sql.NullInt64
	if err := row.Scan(&s.Key, &s.Name, &s.Endpoint, &filters, &actions, &s.ServiceAccountID, &s.CooldownSeconds, &s.Enabled, &fired); err != nil {
		return s, err
	}
	if err := json.Unmarshal([]byte(filters), &s.Filters); err != nil {
		return s, fmt.Errorf("action set %s filters: %w", s.Key, err)
	}
	if err := json.Unmarshal([]byte(actions), &s.Actions); err != nil {
		return s, fmt.Errorf("action set %s actions: %w", s.Key, err)
	}
	if fired.Valid {
		at := time.UnixMilli(fired.Int64).UTC()
		s.LastFiredAt = &at
	}
	return s, nil
}

func actionSetState(ctx context.Context, tx *sql.Tx, key string) (json.RawMessage, error) {
	s, err := scanActionSet(tx.QueryRowContext(ctx, `SELECT `+actionSetColumns+` FROM action_sets WHERE key=?`, key))
	if errors.Is(err, sql.ErrNoRows) {
		return json.RawMessage("null"), nil
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(s)
}

func (a *App) PutActionSet(ctx context.Context, s ActionSet) error {
	if s.Name == "" {
		s.Name = s.Key
	}
	if s.Filters == nil {
		s.Filters = []eval.Condition{}
	}
	if err := a.validateActionSet(s); err != nil {
		return err
	}
	filters, err := json.Marshal(s.Filters)
	if err != nil {
		return err
	}
	actions, err := json.Marshal(s.Actions)
	if err != nil {
		return err
	}
	return a.withTx(ctx, func(tx *sql.Tx) error {
		var endpoints int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM signal_endpoints WHERE key=?`, s.Endpoint).Scan(&endpoints); err != nil {
			return err
		}
		if endpoints == 0 {
			return fmt.Errorf("%w: unknown signal endpoint %q", store.ErrInvalid, s.Endpoint)
		}
		before, err := actionSetState(ctx, tx, s.Key)
		if err != nil {
			return err
		}
		var stored ActionSet
		if err := json.Unmarshal(before, &stored); err != nil {
			return err
		}
		if err := validateFilters(s.Filters, stored.Filters); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO action_sets(key,name,endpoint,filters,actions,service_account_id,cooldown_seconds,enabled)
			VALUES(?,?,?,?,?,?,?,?)
			ON CONFLICT(key) DO UPDATE SET name=excluded.name,endpoint=excluded.endpoint,filters=excluded.filters,actions=excluded.actions,
			service_account_id=excluded.service_account_id,cooldown_seconds=excluded.cooldown_seconds,enabled=excluded.enabled`,
			s.Key, s.Name, s.Endpoint, string(filters), string(actions), s.ServiceAccountID, s.CooldownSeconds, s.Enabled); err != nil {
			return err
		}
		data, err := actionSetState(ctx, tx, s.Key)
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "action_set.put", Target: s.Key, Before: before, Data: data})
	})
}

func (a *App) DeleteActionSet(ctx context.Context, key string) error {
	return a.withTx(ctx, func(tx *sql.Tx) error {
		before, err := actionSetState(ctx, tx, key)
		if err != nil {
			return err
		}
		if string(before) == "null" {
			return fmt.Errorf("%w: action set %s", store.ErrNotFound, key)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM action_runs WHERE action_set=?`, key); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM action_sets WHERE key=?`, key); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "action_set.deleted", Target: key, Before: before})
	})
}

func (a *App) queryActionSets(ctx context.Context, where string, args ...any) ([]ActionSet, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT `+actionSetColumns+` FROM action_sets `+where+` ORDER BY key`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ActionSet{}
	for rows.Next() {
		s, err := scanActionSet(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (a *App) ActionSets(ctx context.Context) ([]ActionSetView, error) {
	sets, err := a.queryActionSets(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make([]ActionSetView, len(sets))
	for i, s := range sets {
		out[i] = ActionSetView{s, a.actionProblems(s)}
	}
	return out, nil
}

func (a *App) ActionRuns(setKey string, limit int) ([]ActionRun, error) {
	var sets int
	if err := a.db.QueryRow(`SELECT count(*) FROM action_sets WHERE key=?`, setKey).Scan(&sets); err != nil {
		return nil, err
	}
	if sets == 0 {
		return nil, fmt.Errorf("%w: action set %s", store.ErrNotFound, setKey)
	}
	rows, err := a.db.Query(`SELECT id,action_set,at,signal_id,status,results FROM action_runs WHERE action_set=? ORDER BY id DESC LIMIT ?`,
		setKey, min(max(limit, 1), listedRuns))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ActionRun{}
	for rows.Next() {
		var run ActionRun
		var at int64
		var results string
		if err := rows.Scan(&run.ID, &run.ActionSet, &at, &run.SignalID, &run.Status, &results); err != nil {
			return nil, err
		}
		run.At = time.UnixMilli(at).UTC()
		if err := json.Unmarshal([]byte(results), &run.Results); err != nil {
			return nil, fmt.Errorf("action run %d results: %w", run.ID, err)
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

func (a *App) claimCooldown(ctx context.Context, key string, cooldown int, now time.Time) (bool, error) {
	var claimed bool
	err := a.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE action_sets SET last_fired_at=? WHERE key=? AND enabled=1
			AND (?=0 OR last_fired_at IS NULL OR last_fired_at <= ?)`,
			now.UnixMilli(), key, cooldown, now.UnixMilli()-int64(cooldown)*1000)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		claimed = n == 1
		return err
	})
	return claimed && err == nil, err
}

func (a *App) execAction(ctx context.Context, p auth.Principal, ac Action) (bool, error) {
	if err := a.authz.Authorize(p, auth.PermStateWrite, ac.Project, ac.Env); err != nil {
		return false, err
	}
	target := ac.Type == actionEnable
	if !target && ac.Type != actionDisable {
		return false, fmt.Errorf("%w: action type %q", store.ErrInvalid, ac.Type)
	}
	changed := false
	err := a.withTx(ctx, func(tx *sql.Tx) error {
		st, err := a.actionState(ac)
		if err != nil {
			return err
		}
		if st.Enabled == target {
			return nil
		}
		st.Enabled, changed = target, true
		return a.store.PutStateTx(ctx, tx, ac.Env, ac.Flag, st)
	})
	return changed && err == nil, err
}

func (a *App) actionState(ac Action) (store.State, error) {
	if project, ok := a.store.FlagProject(ac.Flag); !ok || project != ac.Project {
		return store.State{}, fmt.Errorf("%w: flag %s in project %s", store.ErrNotFound, ac.Flag, ac.Project)
	}
	st, ok := a.store.StateOf(ac.Env, ac.Flag)
	if !ok {
		return store.State{}, fmt.Errorf("%w: environment %s", store.ErrNotFound, ac.Env)
	}
	return st, nil
}

func (a *App) actionStateError(ac Action) error {
	st, err := a.actionState(ac)
	if err != nil || st.Enabled == (ac.Type == actionEnable) {
		return err
	}
	return a.store.ValidateState(ac.Project, st)
}

func errAccountGone(id int64) error {
	return fmt.Errorf("%w: service account %d no longer exists", auth.ErrForbidden, id)
}

func (a *App) actionProblems(s ActionSet) []ActionProblem {
	principal, known := a.servicePrincipal(s.ServiceAccountID)
	problems := []ActionProblem{}
	for _, ac := range s.Actions {
		err := errAccountGone(s.ServiceAccountID)
		if known {
			err = a.authz.Authorize(principal, auth.PermStateWrite, ac.Project, ac.Env)
		}
		if err == nil {
			err = a.actionStateError(ac)
		}
		if err != nil {
			problems = append(problems, ActionProblem{Action: ac, Error: err.Error()})
		}
	}
	return problems
}

func (a *App) actionSet(ctx context.Context, key string) (ActionSetView, error) {
	sets, err := a.queryActionSets(ctx, `WHERE key=?`, key)
	if err != nil {
		return ActionSetView{}, err
	}
	if len(sets) == 0 {
		return ActionSetView{}, fmt.Errorf("%w: action set %s", store.ErrNotFound, key)
	}
	return ActionSetView{sets[0], a.actionProblems(sets[0])}, nil
}

func (a *App) CheckActionSet(ctx context.Context, key string, payload map[string]any) (ActionSetCheck, error) {
	s, err := a.actionSet(ctx, key)
	if err != nil {
		return ActionSetCheck{}, err
	}
	check := ActionSetCheck{Matches: filtersMatch(s.Filters, payload), Filters: make([]FilterCheck, len(s.Filters)), Problems: s.Problems}
	for i, filter := range s.Filters {
		check.Filters[i] = FilterCheck{filter, filtersMatch([]eval.Condition{filter}, payload)}
	}
	return check, nil
}

func (a *App) runActionSets(ctx context.Context, endpoint string, signalID int64, payload map[string]any) []string {
	fired := []string{}
	sets, err := a.queryActionSets(ctx, `WHERE endpoint=? AND enabled=1`, endpoint)
	if err != nil {
		slog.Error("load action sets", "endpoint", endpoint, "err", err)
		a.ops.countWork(workActionSet, false)
		return fired
	}
	for _, s := range sets {
		if !filtersMatch(s.Filters, payload) {
			continue
		}
		claimed, err := a.claimCooldown(ctx, s.Key, s.CooldownSeconds, a.now())
		if err != nil {
			slog.Error("claim action set cooldown", "set", s.Key, "err", err)
			a.ops.countWork(workActionSet, false)
		}
		if !claimed {
			continue
		}
		fired = append(fired, s.Key)
		if err := a.runActionSet(ctx, s, signalID); err != nil {
			slog.Error("record action run", "set", s.Key, "err", err)
		}
	}
	return fired
}

func (a *App) runActionSet(ctx context.Context, s ActionSet, signalID int64) error {
	principal, known := a.servicePrincipal(s.ServiceAccountID)
	ctx = audit.WithActor(store.WithCRBypass(ctx), audit.Actor{Type: "action", ID: s.Key, Name: s.Name})
	status := "ok"
	results := make([]ActionResult, 0, len(s.Actions))
	for _, ac := range s.Actions {
		result := ActionResult{Action: ac}
		var err error
		if known {
			result.Changed, err = a.execAction(ctx, principal, ac)
		} else {
			err = errAccountGone(s.ServiceAccountID)
		}
		if err != nil {
			result.Error, status = err.Error(), "failed"
		}
		results = append(results, result)
	}
	encoded, err := json.Marshal(results)
	if err != nil {
		return err
	}
	data, err := json.Marshal(map[string]any{"set": s.Key, "signal": signalID, "status": status, "results": results})
	if err != nil {
		return err
	}
	err = a.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO action_runs(action_set,at,signal_id,status,results) VALUES(?,?,?,?,?)`,
			s.Key, a.now().UnixMilli(), signalID, status, string(encoded)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM action_runs WHERE action_set=? AND id <=
			(SELECT id FROM action_runs WHERE action_set=? ORDER BY id DESC LIMIT 1 OFFSET ?)`, s.Key, s.Key, listedRuns); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Type: "action.run", Target: s.Key, Data: data})
	})
	a.ops.countWork(workActionSet, status == "ok" && err == nil)
	return err
}

func (a *App) registerSignalRoutes(mux *http.ServeMux) {
	requireAdmin := a.require()
	admin := func(next http.HandlerFunc) http.Handler {
		return requireAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if p, _ := auth.PrincipalFrom(r.Context()); !isAdmin(p) {
				reply(w, nil, fmt.Errorf("%w: admin required", auth.ErrForbidden))
				return
			}
			next(w, r)
		}))
	}
	mux.HandleFunc("POST /api/signals/{endpoint}", a.receiveSignal)
	mux.Handle("GET /api/signal-endpoints", admin(func(w http.ResponseWriter, r *http.Request) {
		out, err := a.SignalEndpoints()
		reply(w, out, err)
	}))
	mux.Handle("PUT /api/signal-endpoints/{key}", admin(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		token, err := a.PutSignalEndpoint(r.Context(), SignalEndpoint{Key: r.PathValue("key"), Name: body.Name})
		if err != nil {
			reply(w, nil, err)
			return
		}
		e, err := a.signalEndpoint(r.PathValue("key"))
		reply(w, struct {
			SignalEndpoint
			Token string `json:"token,omitempty"`
		}{e, token}, err)
	}))
	mux.Handle("POST /api/signal-endpoints/{key}/rotate", admin(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			KeepOldSeconds int `json:"keep_old_seconds"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		seconds := min(max(body.KeepOldSeconds, -1), int(maxOldToken.Seconds())+1)
		token, err := a.RotateSignalToken(r.Context(), r.PathValue("key"), time.Duration(seconds)*time.Second)
		if err != nil {
			reply(w, nil, err)
			return
		}
		e, err := a.signalEndpoint(r.PathValue("key"))
		reply(w, struct {
			SignalEndpoint
			Token string `json:"token"`
		}{e, token}, err)
	}))
	mux.Handle("DELETE /api/signal-endpoints/{key}", admin(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, a.DeleteSignalEndpoint(r.Context(), r.PathValue("key")))
	}))
	mux.Handle("GET /api/signal-endpoints/{key}/signals", admin(func(w http.ResponseWriter, r *http.Request) {
		out, err := a.Signals(r.PathValue("key"), keptSignals)
		reply(w, out, err)
	}))
	mux.Handle("GET /api/action-sets", admin(func(w http.ResponseWriter, r *http.Request) {
		out, err := a.ActionSets(r.Context())
		reply(w, out, err)
	}))
	mux.Handle("PUT /api/action-sets/{key}", admin(func(w http.ResponseWriter, r *http.Request) {
		var s ActionSet
		if err := decode(w, r, &s); err != nil {
			reply(w, nil, err)
			return
		}
		s.Key = r.PathValue("key")
		if err := a.PutActionSet(r.Context(), s); err != nil {
			reply(w, nil, err)
			return
		}
		out, err := a.actionSet(r.Context(), s.Key)
		reply(w, out, err)
	}))
	mux.Handle("POST /api/action-sets/{key}/check", admin(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Payload map[string]any `json:"payload"`
		}
		if err := decode(w, r, &body); err != nil {
			reply(w, nil, err)
			return
		}
		if body.Payload == nil {
			reply(w, nil, fmt.Errorf("%w: payload must be a JSON object", store.ErrInvalid))
			return
		}
		out, err := a.CheckActionSet(r.Context(), r.PathValue("key"), body.Payload)
		reply(w, out, err)
	}))
	mux.Handle("DELETE /api/action-sets/{key}", admin(func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"ok": true}, a.DeleteActionSet(r.Context(), r.PathValue("key")))
	}))
	mux.Handle("GET /api/action-sets/{key}/runs", admin(func(w http.ResponseWriter, r *http.Request) {
		out, err := a.ActionRuns(r.PathValue("key"), listedRuns)
		reply(w, out, err)
	}))
}
