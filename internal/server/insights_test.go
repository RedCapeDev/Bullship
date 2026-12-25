package server

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/config"
	"github.com/redcapedev/bullship/internal/database"
	"github.com/redcapedev/bullship/internal/store"
)

func countRows(t *testing.T, a *App, table string) map[string]int64 {
	t.Helper()
	rows, err := a.db.Query(`SELECT env||'/'||flag||'/'||reason,sum(count) FROM ` + table + ` GROUP BY 1`)
	mustNil(t, err)
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var key string
		var n int64
		mustNil(t, rows.Scan(&key, &n))
		out[key] = n
	}
	mustNil(t, rows.Err())
	return out
}

func seedRaw(t *testing.T, a *App, at time.Time, env, flag, reason string, n int64) {
	t.Helper()
	_, err := a.db.Exec(`INSERT INTO eval_counts(hour,env,flag,reason,count) VALUES(?,?,?,?,?)`, at.Unix(), env, flag, reason, n)
	mustNil(t, err)
}

func seedDaily(t *testing.T, a *App, at time.Time, env, flag, reason string, n int64) {
	t.Helper()
	_, err := a.db.Exec(`INSERT INTO eval_counts_daily(day,env,flag,reason,count) VALUES(?,?,?,?,?)`, at.Unix(), env, flag, reason, n)
	mustNil(t, err)
}

func setCreated(t *testing.T, a *App, flag string, at time.Time) {
	t.Helper()
	_, err := a.db.Exec(`UPDATE flags SET created_at=? WHERE key=?`, at.Unix(), flag)
	mustNil(t, err)
}

func getJSON(t *testing.T, srv *httptest.Server, path string, v any) {
	t.Helper()
	code, body := do(t, srv, "GET", path, "")
	if code != 200 {
		t.Fatalf("GET %s: %d %s", path, code, body)
	}
	mustNil(t, json.Unmarshal([]byte(body), v))
}

func TestCountersIncSwap(t *testing.T) {
	var c Counters
	c.Inc("production", "f", "default", 2)
	c.Inc("production", "f", "default", 3)
	c.Inc("staging", "f", "rule:0", 1)
	c.Inc("staging", "f", "rule:0", 0)
	c.Inc("staging", "f", "rule:0", -4)
	want := map[counterKey]int64{{"production", "f", "default"}: 5, {"staging", "f", "rule:0"}: 1}
	if got := c.Swap(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Swap = %v, want %v", got, want)
	}
	if got := c.Swap(); len(got) != 0 {
		t.Fatalf("second Swap = %v, want empty", got)
	}
}

func TestCountersConcurrentSwapLosesNothing(t *testing.T) {
	c := &Counters{}
	const workers, per = 8, 10000
	var wg sync.WaitGroup
	stop, done := make(chan struct{}), make(chan struct{})
	var sum int64
	go func() {
		defer close(done)
		for {
			for _, n := range c.Swap() {
				sum += n
			}
			select {
			case <-stop:
				return
			default:
			}
		}
	}()
	for range workers {
		wg.Go(func() {
			for i := range per {
				c.Inc("production", fmt.Sprintf("f%d", i%3), "default", 1)
			}
		})
	}
	wg.Wait()
	close(stop)
	<-done
	for _, n := range c.Swap() {
		sum += n
	}
	if sum != workers*per {
		t.Fatalf("counted %d, want %d", sum, workers*per)
	}
}

func TestCountersIncExistingKeyDoesNotAllocate(t *testing.T) {
	var c Counters
	c.Inc("production", "f", "default", 1)
	if n := testing.AllocsPerRun(100, func() { c.Inc("production", "f", "default", 1) }); n > 1 {
		t.Fatalf("allocs = %v, want at most the map key", n)
	}
}

func TestCountersBoundDistinctKeys(t *testing.T) {
	var c Counters
	c.size.Store(maxCounterKeys)
	c.Inc("production", "f", "junk1", 1)
	c.Inc("production", "f", "junk2", 2)
	want := map[counterKey]int64{{"production", "f", overflowReason}: 3}
	if got := c.Swap(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Swap = %v, want %v", got, want)
	}
}

func TestEvaluateCountsAndFlush(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":false,"rules":[{"conditions":[{"attr":"country","op":"eq","value":"PL"}],"value":true}]}`)
	_, token, err := a.auth.CreateKey(bg, "sdk", auth.KeyServer, "production", nil)
	mustNil(t, err)
	do(t, srv, "POST", "/api/environments/production/evaluate/f", `{"country":"PL"}`)
	do(t, srv, "POST", "/api/environments/production/evaluate", `{"country":"PL"}`)
	if got := a.counters.Swap(); len(got) != 0 {
		t.Fatalf("admin evaluations counted: %v", got)
	}
	doAs(t, srv, token, "POST", "/api/environments/production/evaluate/f", `{"country":"PL"}`)
	doAs(t, srv, token, "POST", "/api/environments/production/evaluate/f", `{"country":"DE"}`)
	if code, body := doAs(t, srv, token, "POST", "/api/environments/production/evaluate", `{"country":"PL"}`); code != 200 || strings.TrimSpace(body) != `{"f":true}` {
		t.Fatalf("evaluate all: %d %s", code, body)
	}
	want := map[string]int64{"production/f/rule:0": 2, "production/f/default": 1}
	for range 2 {
		mustNil(t, a.flushInsights(bg, time.Now()))
		if got := countRows(t, a, "eval_counts"); !reflect.DeepEqual(got, want) {
			t.Fatalf("rows = %v, want %v", got, want)
		}
	}
}

func TestFlushUpsertAdds(t *testing.T) {
	a, _ := newTestApp(t)
	now := time.Now()
	a.counters.Inc("production", "f", "default", 4)
	mustNil(t, a.flushInsights(bg, now))
	a.counters.Inc("production", "f", "default", 6)
	mustNil(t, a.flushInsights(bg, now))
	if got := countRows(t, a, "eval_counts")["production/f/default"]; got != 10 {
		t.Fatalf("count = %d, want 10", got)
	}
}

func TestFlushFailureKeepsCounts(t *testing.T) {
	a, _ := newTestApp(t)
	a.sched.Stop()
	a.counters.Inc("production", "f", "default", 7)
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if err := flushCounts(ctx, a.db, a.counters, time.Now()); err == nil {
		t.Fatal("want error on cancelled ctx")
	}
	if got := a.counters.Swap()[counterKey{"production", "f", "default"}]; got != 7 {
		t.Fatalf("kept %d, want 7", got)
	}
}

func TestCloseFlushes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "close.db")
	a, err := New(config.Config{DBPath: path, AdminToken: testAdminToken})
	mustNil(t, err)
	a.counters.Inc("production", "f", "default", 3)
	mustNil(t, a.Close())
	db, err := database.Open(path)
	mustNil(t, err)
	defer db.Close()
	var sum int64
	mustNil(t, db.QueryRow(`SELECT coalesce(sum(count),0) FROM eval_counts`).Scan(&sum))
	if sum != 3 {
		t.Fatalf("sum = %d, want 3", sum)
	}
}

func TestRollupMovesOldHoursToDaily(t *testing.T) {
	a, _ := newTestApp(t)
	now := time.Now().UTC().Truncate(time.Hour)
	old := now.Add(-32 * 24 * time.Hour).Truncate(24 * time.Hour)
	seedRaw(t, a, old, "production", "f", "default", 2)
	seedRaw(t, a, old.Add(5*time.Hour), "production", "f", "default", 3)
	seedRaw(t, a, now.Add(-24*time.Hour), "production", "f", "default", 9)
	seedDaily(t, a, now.Add(-402*24*time.Hour).Truncate(24*time.Hour), "production", "f", "default", 1)
	for range 2 {
		mustNil(t, rollupCounts(bg, a.db, now))
		if got := countRows(t, a, "eval_counts")["production/f/default"]; got != 9 {
			t.Fatalf("raw = %d, want 9", got)
		}
		if got := countRows(t, a, "eval_counts_daily")["production/f/default"]; got != 5 {
			t.Fatalf("daily = %d, want 5", got)
		}
	}
}

func TestFlagsHaveCreatedAt(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	var at int64
	read := func() int64 {
		mustNil(t, a.db.QueryRow(`SELECT created_at FROM flags WHERE key='f'`).Scan(&at))
		return at
	}
	if age := time.Now().Unix() - read(); age < 0 || age > 5 {
		t.Fatalf("created %d s ago", age)
	}
	setCreated(t, a, "f", time.Unix(1000, 0))
	put(t, srv, "/api/flags/f", `{"description":"y"}`)
	if read() != 1000 {
		t.Fatalf("update changed created_at to %d", at)
	}
}

func TestInsightsJobsRun(t *testing.T) {
	previous := insightsFlushEvery
	insightsFlushEvery = 50 * time.Millisecond
	t.Cleanup(func() { insightsFlushEvery = previous })
	a, _ := newTestApp(t)
	a.counters.Inc("production", "f", "default", 1)
	waitForCR(t, 5*time.Second, func() bool { return countRows(t, a, "eval_counts")["production/f/default"] == 1 })
}

func countedConfig(t testing.TB, a *App) *eval.Config {
	t.Helper()
	if err := a.store.PutFlag(bg, store.FlagDef{Key: "f"}); err != nil {
		t.Fatal(err)
	}
	st := store.State{Enabled: true, Default: json.RawMessage("false"), Rules: []eval.Rule{{
		Conditions: []eval.Condition{{Attr: "country", Op: "eq", Value: "PL"}}, Value: json.RawMessage("true"),
	}}}
	if err := a.store.PutState(bg, "production", "f", st); err != nil {
		t.Fatal(err)
	}
	cfg, _ := a.store.Config("production", nil)
	return cfg
}

func TestEvaluateAllCounted(t *testing.T) {
	a, _ := newTestApp(t)
	a.sched.Stop()
	cfg := countedConfig(t, a)
	ctx := map[string]any{"country": "PL"}
	if got, want := (&sdkCall{app: a}).evaluateAll("production", cfg, ctx), cfg.EvaluateAll(ctx); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if n := a.counters.Swap()[counterKey{"production", "f", "rule:0"}]; n != 1 {
		t.Fatalf("counted %d, want 1", n)
	}
}

func BenchmarkEvaluateWithCounters(b *testing.B) {
	a, err := New(config.Config{DBPath: filepath.Join(b.TempDir(), "b.db"), AdminToken: testAdminToken})
	if err != nil {
		b.Fatal(err)
	}
	defer a.Close()
	cfg := countedConfig(b, a)
	ctx := map[string]any{"country": "PL"}
	call := &sdkCall{app: a}
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			call.evaluateAll("production", cfg, ctx)
		}
	})
}

func TestClientTrackerCountsAndCaps(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	tr := newClientTracker(func() time.Time { return now })
	for i := range 1500 {
		tr.Seen("k1", "shop", "bullship-go/0.1.0", fmt.Sprintf("i%d", i))
	}
	tr.Seen("k1", "shop", "bullship-go/0.1.0", "")
	tr.Seen("k2", "", "curl/8", "")
	list := tr.List()
	if len(list) != 2 {
		t.Fatalf("clients = %d, want 2", len(list))
	}
	if k1 := list[0]; k1.KeyID != "k1" || k1.Instances != 1000 || k1.RequestsLastHour != 1501 || k1.App != "shop" {
		t.Fatalf("k1 = %+v", k1)
	}
	now = now.Add(61 * time.Minute)
	if got := tr.List()[0].RequestsLastHour; got != 0 {
		t.Fatalf("after 61m = %d, want 0", got)
	}
}

func TestClientTrackerTruncatesAndBoundsClients(t *testing.T) {
	tr := newClientTracker(time.Now)
	tr.Seen("k", strings.Repeat("a", 500), strings.Repeat("b", 500), "")
	if c := tr.List()[0]; len(c.App) != 64 || len(c.SDK) != 64 {
		t.Fatalf("not truncated: %d/%d", len(c.App), len(c.SDK))
	}
	for i := range 10500 {
		tr.Seen("k", fmt.Sprintf("app%d", i), "sdk", "")
	}
	if n := len(tr.List()); n != maxClients {
		t.Fatalf("clients = %d, want %d", n, maxClients)
	}
}

func TestClientTrackerBoundsInstancesAcrossClients(t *testing.T) {
	tr := newClientTracker(time.Now)
	for app := range maxTrackedInstances/maxClientInstances + 5 {
		for i := range maxClientInstances {
			tr.Seen("k", fmt.Sprintf("app%d", app), "sdk", fmt.Sprintf("i%d", i))
		}
	}
	total := 0
	for _, c := range tr.List() {
		total += c.Instances
	}
	if total != maxTrackedInstances {
		t.Fatalf("instances = %d, want %d", total, maxTrackedInstances)
	}
}

func TestClientTrackerPrune(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	tr := newClientTracker(func() time.Time { return now })
	tr.Seen("k", "app", "sdk", "i")
	now = now.Add(25 * time.Hour)
	tr.Prune()
	if n := len(tr.List()); n != 0 || tr.instances != 0 {
		t.Fatalf("after prune: %d clients, %d instances", n, tr.instances)
	}
}

func TestTrackClientMiddleware(t *testing.T) {
	a, srv := newTestApp(t)
	_, token, err := a.auth.CreateKey(bg, "sdk", auth.KeyServer, "production", nil)
	mustNil(t, err)
	res := rawReq(t, srv, "GET", "/api/environments/production/config", token, map[string]string{"X-Bullship-App": "shop", "X-Bullship-Instance": "pod-1"})
	res.Body.Close()
	if list := a.clients.List(); len(list) != 1 || list[0].App != "shop" || list[0].Instances != 1 {
		t.Fatalf("clients = %+v", list)
	}
	do(t, srv, "GET", "/api/environments/production/config", "")
	if n := len(a.clients.List()); n != 1 {
		t.Fatalf("admin request tracked: %d clients", n)
	}
}

func TestMetricsEndpoint(t *testing.T) {
	a, srv := newTestApp(t)
	a.sched.Stop()
	put(t, srv, "/api/projects/p2", `{"name":"P2"}`)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/flags/other", `{"description":"x","project":"p2"}`)
	_, token, err := a.auth.CreateKey(bg, "sdk", auth.KeyServer, "production", []string{"default"})
	mustNil(t, err)
	body := `{"buckets":[{"flag":"f","reason":"rule:0","count":12},{"flag":"f","reason":"default","count":3},` +
		`{"flag":"ghost","reason":"default","count":5},{"flag":"other","reason":"default","count":5}]}`
	if code, resp := doAs(t, srv, token, "POST", "/api/metrics", body); code != 204 {
		t.Fatalf("status %d %s", code, resp)
	}
	want := map[counterKey]int64{{"production", "f", "rule:0"}: 12, {"production", "f", "default"}: 3}
	if got := a.counters.Swap(); !reflect.DeepEqual(got, want) {
		t.Fatalf("counted %v, want %v", got, want)
	}
}

func TestMetricsRejectsHostileInput(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	_, token, err := a.auth.CreateKey(bg, "sdk", auth.KeyServer, "production", nil)
	mustNil(t, err)
	_, clientToken, err := a.auth.CreateKey(bg, "web", auth.KeyClient, "production", nil)
	mustNil(t, err)
	valid := `{"flag":"f","reason":"default","count":1}`
	bucket := func(flag, reason string, count int64) string {
		return fmt.Sprintf(`{"buckets":[%s,{"flag":%q,"reason":%q,"count":%d}]}`, valid, flag, reason, count)
	}
	for name, body := range map[string]string{
		"zero":         bucket("f", "default", 0),
		"negative":     bucket("f", "default", -1),
		"huge":         bucket("f", "default", 1_000_000_001),
		"reason chars": bucket("f", "Rule 0", 1),
		"long reason":  bucket("f", strings.Repeat("a", 97), 1),
		"junk reason":  bucket("f", "junk", 1),
		"flag key":     bucket("BAD KEY", "default", 1),
		"too many":     `{"buckets":[` + strings.Repeat(valid+",", 1000) + valid + `]}`,
		"not json":     "not json",
	} {
		if code, _ := doAs(t, srv, token, "POST", "/api/metrics", body); code != 400 {
			t.Errorf("%s: %d, want 400", name, code)
		}
	}
	for name, tc := range map[string]struct {
		token string
		want  int
	}{"client": {clientToken, 403}, "none": {"", 401}, "admin": {testAdminToken, 403}} {
		if code, _ := doAs(t, srv, tc.token, "POST", "/api/metrics", `{"buckets":[`+valid+`]}`); code != tc.want {
			t.Errorf("%s key: %d, want %d", name, code, tc.want)
		}
	}
	if got := a.counters.Swap(); len(got) != 0 {
		t.Fatalf("rejected input counted: %v", got)
	}
}

func TestFlagInsightsHourly(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	now := time.Now().UTC().Truncate(time.Hour)
	seedRaw(t, a, now.Add(-time.Hour), "production", "f", "default", 5)
	seedRaw(t, a, now.Add(-time.Hour), "staging", "f", "rule:0", 2)
	seedRaw(t, a, now.Add(-3*time.Hour), "production", "f", "default", 4)
	var got FlagInsights
	getJSON(t, srv, fmt.Sprintf("/api/insights/flags/f?from=%s&to=%s", now.Add(-6*time.Hour).Format(time.RFC3339), now.Format(time.RFC3339)), &got)
	if got.Granularity != "hour" || got.Total != 11 || len(got.Series) != 7 {
		t.Fatalf("%+v", got)
	}
	if got.Series[5].Count != 7 || got.Series[3].Count != 4 || got.Series[6].Count != 0 {
		t.Fatalf("series %+v", got.Series)
	}
	if !reflect.DeepEqual(got.Envs, map[string]int64{"production": 9, "staging": 2}) || !reflect.DeepEqual(got.Reasons, map[string]int64{"default": 9, "rule:0": 2}) {
		t.Fatalf("envs %v reasons %v", got.Envs, got.Reasons)
	}
}

func TestFlagInsightsDaily(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	now := time.Now().UTC().Truncate(time.Hour)
	day := now.Add(-35 * 24 * time.Hour).Truncate(24 * time.Hour)
	seedDaily(t, a, day, "production", "f", "default", 10)
	seedRaw(t, a, day.Add(3*time.Hour), "production", "f", "default", 1)
	seedRaw(t, a, now.Add(-48*time.Hour), "production", "f", "default", 3)
	path := fmt.Sprintf("/api/insights/flags/f?from=%s&to=%s", now.Add(-40*24*time.Hour).Format(time.RFC3339), now.Format(time.RFC3339))
	for range 2 {
		var got FlagInsights
		getJSON(t, srv, path, &got)
		if got.Granularity != "day" || got.Total != 14 || len(got.Series) != 41 || got.Series[5].Count != 11 || !got.Series[5].T.Equal(day) {
			t.Fatalf("%+v", got)
		}
		mustNil(t, rollupCounts(bg, a.db, now))
	}
}

func TestFlagInsightsErrors(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	for path, want := range map[string]int{
		"/api/insights/flags/nope": 404,
		"/api/insights/flags/f?from=2026-01-02T00:00:00Z&to=2026-01-01T00:00:00Z": 400,
		"/api/insights/flags/f?from=garbage":                                      400,
		"/api/insights/flags/f?from=2025-01-01T00:00:00Z&to=2026-02-06T00:00:00Z": 400,
		"/api/insights/sparklines?days=0":                                         400,
		"/api/insights/sparklines?days=31":                                        400,
		"/api/insights/flags/f?from=2025-01-01T00:00:00Z&to=2025-01-01T00:00:00Z": 200,
	} {
		if code, body := do(t, srv, "GET", path, ""); code != want {
			t.Errorf("%s: %d %s, want %d", path, code, body, want)
		}
	}
	_, body := do(t, srv, "GET", "/api/insights/flags/f", "")
	for _, want := range []string{`"total":0`, `"series":[{`, `"envs":{}`, `"reasons":{}`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s in %s", want, body)
		}
	}
}

func TestSparklines(t *testing.T) {
	a, srv := newTestApp(t)
	if _, body := do(t, srv, "GET", "/api/insights/sparklines", ""); strings.TrimSpace(body) != "{}" {
		t.Fatalf("empty: %s", body)
	}
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	seedRaw(t, a, today, "production", "f", "default", 3)
	seedRaw(t, a, today.Add(-48*time.Hour), "production", "f", "default", 4)
	seedRaw(t, a, today.Add(-49*time.Hour), "production", "f", "default", 100)
	seedRaw(t, a, today, "production", "deleted", "default", 1)
	if _, body := do(t, srv, "GET", "/api/insights/sparklines?days=3", ""); strings.TrimSpace(body) != `{"f":[4,0,3]}` {
		t.Fatalf("got %s", body)
	}
}

func TestClientsEndpoint(t *testing.T) {
	a, srv := newTestApp(t)
	if _, body := do(t, srv, "GET", "/api/insights/clients", ""); strings.TrimSpace(body) != "[]" {
		t.Fatalf("empty: %s", body)
	}
	a.clients.Seen("k1", "shop", "bullship-go/0.1.0", "pod-1")
	var got []ClientInfo
	getJSON(t, srv, "/api/insights/clients", &got)
	if len(got) != 1 || got[0].KeyID != "k1" || got[0].App != "shop" || got[0].Instances != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestStaleFlags(t *testing.T) {
	a, srv := newTestApp(t)
	now := time.Now().UTC().Truncate(time.Hour)
	for _, key := range []string{"never", "busy", "fresh", "const", "old", "gone", "mixed"} {
		put(t, srv, "/api/flags/"+key, `{"description":"x"}`)
		if key != "fresh" {
			setCreated(t, a, key, now.Add(-40*24*time.Hour))
		}
	}
	put(t, srv, "/api/environments/production/flags/const", `{"enabled":true,"default":true}`)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/environments/staging/flags/const", `{"enabled":true,"default": true}`)
	put(t, srv, "/api/environments/production/flags/mixed", `{"enabled":true,"default":true}`)
	seedRaw(t, a, now.Add(-5*24*time.Hour), "production", "busy", "rule:0", 3)
	seedRaw(t, a, now.Add(-2*24*time.Hour), "production", "const", "default", 8)
	seedRaw(t, a, now.Add(-2*24*time.Hour), "production", "mixed", "default", 8)
	seedDaily(t, a, now.Add(-45*24*time.Hour).Truncate(24*time.Hour), "production", "old", "default", 1)
	do(t, srv, "DELETE", "/api/flags/gone", "")
	stale := func() map[string]StaleFlag {
		var list []StaleFlag
		getJSON(t, srv, "/api/insights/stale", &list)
		out := map[string]StaleFlag{}
		for _, s := range list {
			out[s.Flag] = s
		}
		return out
	}
	got := stale()
	if len(got) != 3 || got["never"].Kind != "unused" || got["old"].Kind != "unused" || got["const"].Kind != "constant" {
		t.Fatalf("stale = %+v", got)
	}
	if got["never"].LastEvaluated != nil || got["old"].LastEvaluated == nil || string(got["const"].Value) != "true" {
		t.Fatalf("details = %+v", got)
	}
	put(t, srv, "/api/settings/stale_after_days", `3`)
	if got := stale(); got["busy"].Kind != "unused" {
		t.Fatalf("busy not stale at 3 days: %+v", got)
	}
}

func TestStaleFlagsUseDetails(t *testing.T) {
	a, srv := newTestApp(t)
	now := time.Now().UTC()
	day := func(offset int) string { return now.AddDate(0, 0, offset).Format(time.DateOnly) }
	for key, body := range map[string]string{
		"new-overdue":       `{"owner":"Ops","purpose":"release","remove_by":"` + day(-2) + `"}`,
		"new-later":         `{"remove_by":"` + day(1) + `"}`,
		"old-overdue":       `{"remove_by":"` + day(-2) + `"}`,
		"old-permanent":     `{"purpose":"permission"}`,
		"old-operational":   `{"purpose":"operational","remove_by":"` + day(1) + `"}`,
		"permanent-overdue": `{"purpose":"operational","remove_by":"` + day(-2) + `"}`,
	} {
		put(t, srv, "/api/flags/"+key, body)
		if !strings.HasPrefix(key, "new") {
			setCreated(t, a, key, now.Add(-40*24*time.Hour))
		}
	}
	var list []StaleFlag
	getJSON(t, srv, "/api/insights/stale", &list)
	got := map[string]string{}
	for _, item := range list {
		got[item.Flag] = item.Kind
		if item.Flag == "new-overdue" && (item.Owner != "Ops" || item.Purpose != "release" || item.RemoveBy != day(-2)) {
			t.Errorf("details %+v", item)
		}
	}
	want := map[string]string{"new-overdue": "overdue", "old-overdue": "unused", "permanent-overdue": "unused"}
	if !maps.Equal(got, want) {
		t.Fatalf("stale = %v, want %v", got, want)
	}

	put(t, srv, "/api/flags/new-later", `{"remove_by":"2026-03-10"}`)
	for at, overdue := range map[string]bool{"2026-03-10T23:59:59Z": false, "2026-03-11T00:00:00Z": true} {
		moment, err := time.Parse(time.RFC3339, at)
		mustNil(t, err)
		flags, err := a.staleFlags(bg, moment)
		mustNil(t, err)
		if listed := slices.ContainsFunc(flags, func(f StaleFlag) bool { return f.Flag == "new-later" }); listed != overdue {
			t.Errorf("at %s: listed %v, want %v", at, listed, overdue)
		}
	}
}

func TestStaleAfterDaysSetting(t *testing.T) {
	a, srv := newTestApp(t)
	if v, err := a.authz.Setting("stale_after_days"); err != nil || string(v) != "30" {
		t.Fatalf("default = %s %v", v, err)
	}
	for value, want := range map[string]int{`0`: 400, `401`: 400, `"x"`: 400, `1.5`: 400, `null`: 400, `1`: 200, `400`: 200} {
		if code, body := do(t, srv, http.MethodPut, "/api/settings/stale_after_days", value); code != want {
			t.Errorf("%s: %d %s, want %d", value, code, body, want)
		}
	}
}

func TestInsightsRespectProjectVisibility(t *testing.T) {
	a, srv := newTestApp(t)
	token, _ := sessionToken(t, a, "viewer")
	put(t, srv, "/api/projects/secret", `{"name":"Secret","visibility":"private"}`)
	put(t, srv, "/api/flags/s", `{"description":"x","project":"secret"}`)
	setCreated(t, a, "s", time.Now().Add(-40*24*time.Hour))
	seedRaw(t, a, time.Now().UTC().Truncate(24*time.Hour), "production", "s", "default", 1)
	if code, _ := doSession(t, srv, token, "GET", "/api/insights/flags/s", ""); code != 404 {
		t.Fatalf("private flag insights: %d, want 404", code)
	}
	for _, path := range []string{"/api/insights/stale", "/api/insights/sparklines"} {
		if code, body := doSession(t, srv, token, "GET", path, ""); code != 200 || strings.Contains(body, `"s"`) {
			t.Errorf("%s: %d %s", path, code, body)
		}
		if _, body := do(t, srv, "GET", path, ""); !strings.Contains(body, `"s"`) {
			t.Errorf("%s as admin: %s", path, body)
		}
	}
}

func TestStreamCountsAndKeepsClientAlive(t *testing.T) {
	a, _ := newTestApp(t)
	a.sched.Stop()
	countedConfig(t, a)
	_, token, err := a.auth.CreateKey(bg, "web", auth.KeyClient, "production", nil)
	mustNil(t, err)
	mux := http.NewServeMux()
	mux.Handle("GET /api/environments/{env}/stream", a.require(auth.KeyClient)(a.trackClient(a.streamHandler(10*time.Millisecond))))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	_, stop := openSSE(t, srv, "/api/environments/production/stream", token)
	defer stop()
	waitForCR(t, 5*time.Second, func() bool { return len(a.clients.List()) == 1 })
	first := a.clients.List()[0]
	waitForCR(t, 5*time.Second, func() bool { return a.clients.List()[0].LastSeen.After(first.LastSeen) })
	if got := a.clients.List()[0].RequestsLastHour; got != 1 {
		t.Fatalf("requests = %d, want 1", got)
	}
	want := map[counterKey]int64{{"production", "f", "stream"}: 1}
	if got := a.counters.Swap(); !reflect.DeepEqual(got, want) {
		t.Fatalf("counted %v, want %v", got, want)
	}
}

func TestDeletedFlagLosesItsCounts(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	now := time.Now().UTC().Truncate(24 * time.Hour)
	seedRaw(t, a, now, "production", "f", "default", 1)
	seedDaily(t, a, now, "production", "f", "default", 1)
	do(t, srv, "DELETE", "/api/flags/f", "")
	if raw, daily := countRows(t, a, "eval_counts"), countRows(t, a, "eval_counts_daily"); len(raw)+len(daily) != 0 {
		t.Fatalf("left over: %v %v", raw, daily)
	}
}

func TestStreamRowsAreNotEvaluations(t *testing.T) {
	a, srv := newTestApp(t)
	now := time.Now().UTC().Truncate(time.Hour)
	at := now.Add(-2 * time.Hour)
	for _, key := range []string{"ruled", "differs", "plain", "idle"} {
		put(t, srv, "/api/flags/"+key, `{"description":"x"}`)
		setCreated(t, a, key, now.Add(-40*24*time.Hour))
	}
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/environments/production/flags/ruled", `{"enabled":true,"default":false,"rules":[{"conditions":[],"value":true}]}`)
	put(t, srv, "/api/environments/production/flags/differs", `{"enabled":true,"default":true}`)
	for _, key := range []string{"ruled", "differs", "plain"} {
		seedRaw(t, a, at, "production", key, "stream", 5)
	}
	seedRaw(t, a, at, "production", "ruled", "default", 2)

	var list []StaleFlag
	getJSON(t, srv, "/api/insights/stale", &list)
	got := map[string]StaleFlag{}
	for _, s := range list {
		got[s.Flag] = s
	}
	if len(got) != 2 || got["plain"].Kind != "constant" || got["idle"].Kind != "unused" {
		t.Fatalf("stale = %+v", got)
	}
	if got["plain"].LastEvaluated != nil {
		t.Fatalf("stream counted as an evaluation: %+v", got["plain"])
	}
	var flag FlagInsights
	getJSON(t, srv, "/api/insights/flags/ruled", &flag)
	if flag.Total != 2 || !reflect.DeepEqual(flag.Reasons, map[string]int64{"default": 2}) {
		t.Fatalf("insights = %+v", flag)
	}
	var lines map[string][]int64
	getJSON(t, srv, "/api/insights/sparklines", &lines)
	if len(lines) != 1 || lines["ruled"] == nil {
		t.Fatalf("sparklines = %v", lines)
	}
}
