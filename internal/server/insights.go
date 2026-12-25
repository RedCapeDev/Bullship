package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
)

const (
	rawRetention        = 30 * 24 * time.Hour
	dailyRetention      = 400 * 24 * time.Hour
	maxHourlyRange      = 7 * 24 * time.Hour
	maxCounterKeys      = 200_000
	overflowReason      = "other"
	streamReason        = "stream"
	maxMetricBuckets    = 1000
	maxMetricCount      = 1_000_000_000
	maxClients          = 10_000
	maxClientInstances  = 1000
	maxTrackedInstances = 100_000
	maxClientLabel      = 64
	clientTTL           = 24 * time.Hour
)

var (
	insightsFlushEvery  = time.Minute
	insightsRollupEvery = time.Hour
	metricReason        = regexp.MustCompile(`^(default|disabled|rule:[0-9]{1,4}(:variant:[0-9]{1,4})?)$`)
)

type counterKey struct{ Env, Flag, Reason string }

type Counters struct {
	m    sync.Map
	size atomic.Int64
}

func (c *Counters) Inc(env, flag, reason string, n int64) {
	if n <= 0 {
		return
	}
	key := counterKey{env, flag, reason}
	if v, ok := c.m.Load(key); ok {
		v.(*atomic.Int64).Add(n)
		return
	}
	if c.size.Load() >= maxCounterKeys && reason != streamReason {
		key.Reason = overflowReason
	}
	v, loaded := c.m.LoadOrStore(key, new(atomic.Int64))
	if !loaded {
		c.size.Add(1)
	}
	v.(*atomic.Int64).Add(n)
}

func (c *Counters) Swap() map[counterKey]int64 {
	out := map[counterKey]int64{}
	c.m.Range(func(k, v any) bool {
		if n := v.(*atomic.Int64).Swap(0); n != 0 {
			out[k.(counterKey)] = n
		}
		return true
	})
	return out
}

func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func flushCounts(ctx context.Context, db *sql.DB, c *Counters, now time.Time) error {
	counts := c.Swap()
	if len(counts) == 0 {
		return nil
	}
	hour := now.UTC().Truncate(time.Hour).Unix()
	err := inTx(ctx, db, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO eval_counts(hour,env,flag,reason,count) VALUES(?,?,?,?,?)
			ON CONFLICT(hour,env,flag,reason) DO UPDATE SET count=count+excluded.count`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for k, n := range counts {
			if _, err := stmt.ExecContext(ctx, hour, k.Env, k.Flag, k.Reason, n); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		for k, n := range counts {
			c.Inc(k.Env, k.Flag, k.Reason, n)
		}
		return fmt.Errorf("flush evaluation counts: %w", err)
	}
	return nil
}

func rollupCounts(ctx context.Context, db *sql.DB, now time.Time) error {
	rawCutoff := now.Add(-rawRetention).Unix()
	dailyCutoff := now.Add(-dailyRetention).Unix()
	return inTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO eval_counts_daily(day,env,flag,reason,count)
			SELECT hour-hour%86400,env,flag,reason,sum(count) FROM eval_counts WHERE hour<? GROUP BY 1,2,3,4
			ON CONFLICT(day,env,flag,reason) DO UPDATE SET count=count+excluded.count`, rawCutoff); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM eval_counts WHERE hour<?`, rawCutoff); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM eval_counts_daily WHERE day<?`, dailyCutoff)
		return err
	})
}

func (a *App) flushInsights(ctx context.Context, now time.Time) error {
	a.clients.Prune()
	return flushCounts(ctx, a.db, a.counters, now)
}

type sdkCall struct {
	app *App
	key clientKey
}

type sdkCallKey struct{}

func sdkCallFrom(ctx context.Context) *sdkCall {
	call, _ := ctx.Value(sdkCallKey{}).(*sdkCall)
	return call
}

func (c *sdkCall) count(env, flag, reason string) {
	if c != nil {
		c.app.counters.Inc(env, flag, reason, 1)
	}
}

func (c *sdkCall) touch() {
	if c != nil {
		c.app.clients.touch(c.key)
	}
}

func (c *sdkCall) evaluateAll(env string, cfg *eval.Config, ctx map[string]any) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(cfg.Flags))
	for key := range cfg.Flags {
		value, reason, _ := cfg.Evaluate(key, ctx)
		out[key] = value
		c.count(env, key, reason)
	}
	return out
}

func (c *sdkCall) countStream(env string, cfg *eval.Config) {
	for key := range cfg.Flags {
		c.count(env, key, streamReason)
	}
}

type ClientInfo struct {
	KeyID            string    `json:"key_id"`
	App              string    `json:"app"`
	SDK              string    `json:"sdk"`
	LastSeen         time.Time `json:"last_seen"`
	RequestsLastHour int64     `json:"requests_last_hour"`
	Instances        int       `json:"instances"`
}

type clientKey struct{ keyID, app, sdk string }

type minuteCount struct{ minute, count int64 }

type trackedClient struct {
	lastSeen  time.Time
	instances map[string]struct{}
	minutes   [60]minuteCount
}

type ClientTracker struct {
	now       func() time.Time
	mu        sync.Mutex
	clients   map[clientKey]*trackedClient
	instances int
}

func newClientTracker(now func() time.Time) *ClientTracker {
	return &ClientTracker{now: now, clients: map[clientKey]*trackedClient{}}
}

func clip(s string) string {
	if len(s) > maxClientLabel {
		return s[:maxClientLabel]
	}
	return s
}

func (t *ClientTracker) Seen(keyID, app, sdk, instance string) clientKey {
	key := clientKey{keyID, clip(app), clip(sdk)}
	instance = clip(instance)
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	c := t.clients[key]
	if c == nil {
		if len(t.clients) >= maxClients {
			return key
		}
		c = &trackedClient{instances: map[string]struct{}{}}
		t.clients[key] = c
	}
	c.lastSeen = now
	minute := now.Unix() / 60
	slot := &c.minutes[minute%60]
	if slot.minute != minute {
		*slot = minuteCount{minute: minute}
	}
	slot.count++
	if instance == "" || len(c.instances) >= maxClientInstances || t.instances >= maxTrackedInstances {
		return key
	}
	if _, ok := c.instances[instance]; !ok {
		c.instances[instance] = struct{}{}
		t.instances++
	}
	return key
}

func (t *ClientTracker) touch(key clientKey) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if c := t.clients[key]; c != nil {
		c.lastSeen = t.now()
	}
}

func (t *ClientTracker) List() []ClientInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	oldest := t.now().Unix()/60 - 59
	out := make([]ClientInfo, 0, len(t.clients))
	for key, c := range t.clients {
		info := ClientInfo{KeyID: key.keyID, App: key.app, SDK: key.sdk, LastSeen: c.lastSeen.UTC(), Instances: len(c.instances)}
		for _, slot := range c.minutes {
			if slot.minute >= oldest {
				info.RequestsLastHour += slot.count
			}
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastSeen.Equal(out[j].LastSeen) {
			return out[i].LastSeen.After(out[j].LastSeen)
		}
		a, b := out[i], out[j]
		return a.KeyID+"\x00"+a.App+"\x00"+a.SDK < b.KeyID+"\x00"+b.App+"\x00"+b.SDK
	})
	return out
}

func (t *ClientTracker) Prune() {
	t.mu.Lock()
	defer t.mu.Unlock()
	cutoff := t.now().Add(-clientTTL)
	for key, c := range t.clients {
		if c.lastSeen.Before(cutoff) {
			t.instances -= len(c.instances)
			delete(t.clients, key)
		}
	}
}

func (a *App) trackClient(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := auth.PrincipalFrom(r.Context())
		if ok && p.Kind == "apikey" && (p.KeyType == auth.KeyServer || p.KeyType == auth.KeyClient) {
			key := a.clients.Seen(p.ID, r.Header.Get("X-Bullship-App"), r.UserAgent(), r.Header.Get("X-Bullship-Instance"))
			r = r.WithContext(context.WithValue(r.Context(), sdkCallKey{}, &sdkCall{app: a, key: key}))
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) requireServerKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := a.auth.Authenticate(r)
		if err != nil {
			reply(w, nil, err)
			return
		}
		if c, ok := r.Context().Value(callerKey{}).(*caller); ok {
			c.Principal = p
		}
		if p.Kind != "apikey" || p.KeyType != auth.KeyServer {
			reply(w, nil, fmt.Errorf("%w: server key required", auth.ErrForbidden))
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), p)))
	})
}

func (a *App) ingestMetrics(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Buckets []struct {
			Flag   string `json:"flag"`
			Reason string `json:"reason"`
			Count  int64  `json:"count"`
		} `json:"buckets"`
	}
	if err := decode(w, r, &body); err != nil {
		reply(w, nil, err)
		return
	}
	if len(body.Buckets) > maxMetricBuckets {
		reply(w, nil, fmt.Errorf("%w: more than %d buckets", store.ErrInvalid, maxMetricBuckets))
		return
	}
	for _, b := range body.Buckets {
		if !store.ValidKey(b.Flag) || !metricReason.MatchString(b.Reason) || b.Count <= 0 || b.Count > maxMetricCount {
			reply(w, nil, fmt.Errorf("%w: metric bucket needs a flag key, a reason and a count from 1 to %d", store.ErrInvalid, maxMetricCount))
			return
		}
	}
	p, _ := auth.PrincipalFrom(r.Context())
	cfg, ok := a.store.Config(p.Env, p.Projects)
	if !ok {
		reply(w, nil, fmt.Errorf("%w: environment %s", store.ErrNotFound, p.Env))
		return
	}
	for _, b := range body.Buckets {
		if _, ok := cfg.Flags[b.Flag]; ok {
			a.counters.Inc(p.Env, b.Flag, b.Reason, b.Count)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

type Point struct {
	T     time.Time `json:"t"`
	Count int64     `json:"count"`
}

type FlagInsights struct {
	Flag        string           `json:"flag"`
	From        time.Time        `json:"from"`
	To          time.Time        `json:"to"`
	Granularity string           `json:"granularity"`
	Total       int64            `json:"total"`
	Series      []Point          `json:"series"`
	Envs        map[string]int64 `json:"envs"`
	Reasons     map[string]int64 `json:"reasons"`
}

type StaleFlag struct {
	Flag          string          `json:"flag"`
	Project       string          `json:"project"`
	Kind          string          `json:"kind"`
	LastEvaluated *time.Time      `json:"last_evaluated,omitempty"`
	Value         json.RawMessage `json:"value,omitempty"`
	CodeRefs      *int            `json:"code_references,omitempty"`
	Owner         string          `json:"owner,omitempty"`
	Purpose       string          `json:"purpose,omitempty"`
	RemoveBy      string          `json:"remove_by,omitempty"`
}

const allCounts = `(SELECT hour AS at,env,flag,reason,count FROM eval_counts
	UNION ALL SELECT day,env,flag,reason,count FROM eval_counts_daily)`

func (a *App) flagInsights(ctx context.Context, flag string, from, to, now time.Time) (FlagInsights, error) {
	from, to = from.UTC(), to.UTC()
	out := FlagInsights{Flag: flag, From: from, To: to, Granularity: "day", Series: []Point{}, Envs: map[string]int64{}, Reasons: map[string]int64{}}
	step := 24 * time.Hour
	if to.Sub(from) <= maxHourlyRange && !from.Before(now.Add(-rawRetention)) {
		out.Granularity, step = "hour", time.Hour
	}
	first, last := from.Truncate(step), to.Truncate(step)
	for at := first; !at.After(last); at = at.Add(step) {
		out.Series = append(out.Series, Point{T: at})
	}
	rows, err := a.db.QueryContext(ctx, `SELECT at,env,reason,count FROM `+allCounts+` WHERE flag=? AND reason<>? AND at>=? AND at<?`,
		flag, streamReason, first.Unix(), last.Add(step).Unix())
	if err != nil {
		return FlagInsights{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var at, count int64
		var env, reason string
		if err := rows.Scan(&at, &env, &reason, &count); err != nil {
			return FlagInsights{}, err
		}
		out.Series[(at-first.Unix())/int64(step/time.Second)].Count += count
		out.Total += count
		out.Envs[env] += count
		out.Reasons[reason] += count
	}
	return out, rows.Err()
}

func (a *App) sparklines(ctx context.Context, days int, now time.Time) (map[string][]int64, error) {
	first := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, 1-days)
	rows, err := a.db.QueryContext(ctx, `SELECT flag,(at-?)/86400,sum(count) FROM `+allCounts+` WHERE reason<>? AND at>=? AND at<? GROUP BY 1,2`,
		first.Unix(), streamReason, first.Unix(), first.AddDate(0, 0, days).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]int64{}
	for rows.Next() {
		var flag string
		var day, count int64
		if err := rows.Scan(&flag, &day, &count); err != nil {
			return nil, err
		}
		if out[flag] == nil {
			out[flag] = make([]int64, days)
		}
		out[flag][day] = count
	}
	return out, rows.Err()
}

type flagUsage struct {
	created   int64
	last      sql.NullInt64
	varied    bool
	evaluated bool
	streamed  bool
}

func (a *App) flagUsage(ctx context.Context, cutoff int64) (map[string]flagUsage, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT f.key,f.created_at,max(CASE WHEN c.reason<>? THEN c.at END),
			coalesce(max(c.at>=? AND c.reason NOT IN ('default','disabled',?)),0),
			coalesce(max(c.at>=? AND c.reason<>?),0),
			coalesce(max(c.at>=? AND c.reason=?),0)
		FROM flags f LEFT JOIN `+allCounts+` c ON c.flag=f.key GROUP BY f.key`,
		streamReason, cutoff, streamReason, cutoff, streamReason, cutoff, streamReason)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]flagUsage{}
	for rows.Next() {
		var key string
		var usage flagUsage
		if err := rows.Scan(&key, &usage.created, &usage.last, &usage.varied, &usage.evaluated, &usage.streamed); err != nil {
			return nil, err
		}
		out[key] = usage
	}
	return out, rows.Err()
}

func constantDefault(flag store.FlagView) (json.RawMessage, bool) {
	var value []byte
	for _, st := range flag.Environments {
		def := st.Default
		if len(def) == 0 {
			def = json.RawMessage("false")
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, def); err != nil {
			return nil, false
		}
		if value != nil && !bytes.Equal(value, compact.Bytes()) {
			return nil, false
		}
		value = compact.Bytes()
	}
	return value, value != nil
}

func hasActiveRules(flag store.FlagView) bool {
	for _, st := range flag.Environments {
		if st.Enabled && len(st.Rules) > 0 {
			return true
		}
	}
	return false
}

func (a *App) staleFlags(ctx context.Context, now time.Time) ([]StaleFlag, error) {
	raw, err := a.authz.Setting("stale_after_days")
	if err != nil {
		return nil, err
	}
	days, err := strconv.Atoi(string(raw))
	if err != nil {
		return nil, fmt.Errorf("read stale_after_days: %w", err)
	}
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour).Unix()
	usage, err := a.flagUsage(ctx, cutoff)
	if err != nil {
		return nil, err
	}
	refs, err := a.store.CodeRefCounts(ctx)
	if err != nil {
		return nil, err
	}
	today := now.UTC().Format(time.DateOnly)
	out := []StaleFlag{}
	for _, flag := range a.store.List("") {
		use, ok := usage[flag.Key]
		if !ok {
			continue
		}
		overdue := flag.RemoveBy != "" && flag.RemoveBy < today
		kind, value := "", json.RawMessage(nil)
		if use.created <= cutoff {
			kind, value = staleKind(flag, use)
		}
		if kind == "" && overdue {
			kind = "overdue"
		}
		permanent := flag.Purpose == "operational" || flag.Purpose == "permission"
		if kind == "" || permanent && !overdue {
			continue
		}
		stale := StaleFlag{Flag: flag.Key, Project: flag.Project, Kind: kind, Value: value, Owner: flag.Owner, Purpose: flag.Purpose, RemoveBy: flag.RemoveBy}
		if use.last.Valid {
			at := time.Unix(use.last.Int64, 0).UTC()
			stale.LastEvaluated = &at
		}
		if n, covered := refs[flag.Key]; covered {
			stale.CodeRefs = &n
		}
		out = append(out, stale)
	}
	return out, nil
}

func staleKind(flag store.FlagView, use flagUsage) (string, json.RawMessage) {
	if !use.evaluated && !use.streamed {
		return "unused", nil
	}
	value, constant := constantDefault(flag)
	if use.varied || !constant || use.streamed && hasActiveRules(flag) {
		return "", nil
	}
	return "constant", value
}

func parseInsightsRange(r *http.Request, now time.Time) (time.Time, time.Time, error) {
	from, err := parseAuditTime(r.URL.Query().Get("from"), "from")
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	to, err := parseAuditTime(r.URL.Query().Get("to"), "to")
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	if to.IsZero() {
		to = now.UTC()
	}
	if from.IsZero() {
		from = to.Add(-24 * time.Hour)
	}
	if from.After(to) || to.Sub(from) > dailyRetention {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: from must be before to, by at most 400 days", store.ErrInvalid)
	}
	return from, to, nil
}

func (a *App) insightsRoutes(mux *http.ServeMux) {
	admin := a.require()
	mux.Handle("POST /api/metrics", a.requireServerKey(a.trackClient(http.HandlerFunc(a.ingestMetrics))))
	mux.Handle("GET /api/insights/flags/{key}", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		p, _ := auth.PrincipalFrom(r.Context())
		project, ok := a.store.FlagProject(key)
		if !ok || !a.authz.CanSeeProject(p, project) {
			reply(w, nil, fmt.Errorf("%w: flag %s", store.ErrNotFound, key))
			return
		}
		now := a.now()
		from, to, err := parseInsightsRange(r, now)
		if err != nil {
			reply(w, nil, err)
			return
		}
		out, err := a.flagInsights(r.Context(), key, from, to, now)
		reply(w, out, err)
	})))
	mux.Handle("GET /api/insights/sparklines", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		days := 7
		if raw := r.URL.Query().Get("days"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 30 {
				reply(w, nil, fmt.Errorf("%w: days must be from 1 to 30", store.ErrInvalid))
				return
			}
			days = n
		}
		lines, err := a.sparklines(r.Context(), days, a.now())
		if err != nil {
			reply(w, nil, err)
			return
		}
		p, _ := auth.PrincipalFrom(r.Context())
		for key := range lines {
			if project, ok := a.store.FlagProject(key); !ok || !a.authz.CanSeeProject(p, project) {
				delete(lines, key)
			}
		}
		reply(w, lines, nil)
	})))
	mux.Handle("GET /api/insights/clients", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.clients.List(), nil)
	})))
	mux.Handle("GET /api/insights/stale", admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flags, err := a.staleFlags(r.Context(), a.now())
		if err != nil {
			reply(w, nil, err)
			return
		}
		p, _ := auth.PrincipalFrom(r.Context())
		visible := make([]StaleFlag, 0, len(flags))
		for _, flag := range flags {
			if a.authz.CanSeeProject(p, flag.Project) {
				visible = append(visible, flag)
			}
		}
		reply(w, visible, nil)
	})))
}
