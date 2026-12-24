package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bullship-industries/bullship/internal/config"
)

type fakeProm struct {
	url string

	mu      sync.Mutex
	answers map[string]string
	status  int
	calls   map[string]int
	during  func()
}

func newFakeProm(t *testing.T) *fakeProm {
	t.Helper()
	f := &fakeProm{answers: map[string]string{}, calls: map[string]int{}, status: 200}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		f.mu.Lock()
		f.calls[q]++
		answer, status, during := f.answers[q], f.status, f.during
		f.mu.Unlock()
		if during != nil {
			during()
		}
		if answer == "" {
			answer = vector()
		}
		w.WriteHeader(status)
		io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func (f *fakeProm) set(query, answer string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers[query] = answer
}

func (f *fakeProm) count(query string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[query]
}

func vector(values ...string) string {
	series := make([]string, len(values))
	for i, v := range values {
		series[i] = fmt.Sprintf(`{"metric":{"i":"%d"},"value":[1,%q]}`, i, v)
	}
	return `{"status":"success","data":{"resultType":"vector","result":[` + strings.Join(series, ",") + `]}}`
}

func scalar(v string) string {
	return `{"status":"success","data":{"resultType":"scalar","result":[1,"` + v + `"]}}`
}

func metricSetup(t *testing.T) (*App, *httptest.Server, *fakeProm) {
	t.Helper()
	prom := newFakeProm(t)
	app, srv := newTestApp(t, func(c *config.Config) { c.PrometheusURL = prom.url })
	put(t, srv, "/api/release-templates/gradual", gradualTmpl)
	put(t, srv, "/api/flags/"+releaseFlag, `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/"+releaseFlag, `{"enabled":false,"default":false,"rules":[]}`)
	return app, srv, prom
}

func guarded(query, op string, value float64, rollback bool) string {
	s, _ := json.Marshal(Safeguard{Query: query, Op: op, Value: &value, Rollback: rollback})
	return string(s)
}

func startGuarded(t *testing.T, srv *httptest.Server, safeguards ...string) ReleasePlan {
	t.Helper()
	return startPlan(t, srv, `{"template":"gradual","safeguards":[`+strings.Join(safeguards, ",")+`]}`)
}

func eventCount(t *testing.T, app *App, event string) int {
	t.Helper()
	var n int
	mustNil(t, app.db.QueryRow(`SELECT count(*) FROM events WHERE type=?`, event).Scan(&n))
	return n
}

func TestMetricSafeguardPauses(t *testing.T) {
	app, srv, prom := metricSetup(t)
	startGuarded(t, srv, guarded("errors", ">", 5, false))
	prom.set("errors", vector("5"))
	app.checkMetrics(bg)
	if cur := planNow(t, app); cur.State != "active" || len(cur.Checks) != 1 || *cur.Checks[0].Value != 5 || cur.Checks[0].At == nil {
		t.Fatalf("equal value must not trip: %+v", cur)
	}
	prom.set("errors", scalar("7.5"))
	app.checkMetrics(bg)
	cur := planNow(t, app)
	if cur.State != "paused" || cur.Reason != "safeguard query errors returned 7.5, which is > 5" || len(pendingRefs(t, app)) != 0 {
		t.Fatalf("%+v", cur)
	}
	app.checkMetrics(bg)
	app.checkMetrics(bg)
	if prom.count("errors") != 2 || eventCount(t, app, "release.paused") != 1 {
		t.Fatalf("a paused plan was checked again: %d calls, %d events", prom.count("errors"), eventCount(t, app, "release.paused"))
	}
	var actor string
	mustNil(t, app.db.QueryRow(`SELECT actor_type FROM events WHERE type='release.paused'`).Scan(&actor))
	if actor != "safeguard" {
		t.Fatalf("actor = %s", actor)
	}
	code, body := do(t, srv, "GET", relURL("production"), "")
	if code != 200 || !strings.Contains(body, `"checks":[{"safeguard":0,`) || !strings.Contains(body, `"value":7.5`) {
		t.Fatalf("view = %d %s", code, body)
	}
}

func TestMetricSafeguardRollsBack(t *testing.T) {
	app, srv, prom := metricSetup(t)
	startGuarded(t, srv, guarded("latency", ">", 100, false), guarded("success", "<", 0.9, true))
	act(t, srv, "advance", 200)
	prom.set("latency", vector("500"))
	prom.set("success", vector("0.5"))
	app.checkMetrics(bg)
	cur := planNow(t, app)
	if cur.State != "rolled_back" || cur.Current != 0 || livePercent(t, app) != 1 || !strings.Contains(cur.Reason, "success returned 0.5, which is < 0.9") {
		t.Fatalf("%+v", cur)
	}
	app.checkMetrics(bg)
	if prom.count("success") != 1 || eventCount(t, app, "release.rolled_back") != 1 {
		t.Fatal("a rolled back plan was checked again")
	}
}

func TestMetricSafeguardRefusedRollbackIsRecordedOnce(t *testing.T) {
	app, srv, prom := metricSetup(t)
	startGuarded(t, srv, guarded("errors", ">", 5, true))
	put(t, srv, "/api/environments/production/flags/"+releaseFlag, `{"enabled":false,"default":false,"rules":[]}`)
	for _, v := range []string{"6", "7", "8"} {
		prom.set("errors", vector(v))
		app.checkMetrics(bg)
	}
	cur := planNow(t, app)
	if cur.State != "paused" || !strings.Contains(cur.Reason, "rollback refused") || eventCount(t, app, "release.paused") != 1 {
		t.Fatalf("%+v, %d events", cur, eventCount(t, app, "release.paused"))
	}
}

func TestMetricSafeguardInProtectedEnv(t *testing.T) {
	app, srv, prom := metricSetup(t)
	protect(t, srv, "default", "production", 1)
	p := startGuarded(t, srv, guarded("errors", ">", 5, true))
	prom.set("errors", vector("9"))
	app.checkMetrics(bg)
	app.checkMetrics(bg)
	if cur := planNow(t, app); cur.State != "awaiting_approval" || !strings.Contains(cur.Reason, "returned 9") {
		t.Fatalf("%+v", cur)
	}
	approveAndApply(t, app, srv, *p.PendingCR)
	if cur := planNow(t, app); cur.State != "paused" || livePercent(t, app) != 1 {
		t.Fatalf("%+v", cur)
	}
	app.checkMetrics(bg)
	cur := planNow(t, app)
	if cur.State != "rolled_back" || livePercent(t, app) != -1 {
		t.Fatalf("rollback must bypass the change request: %+v", cur)
	}
}

func TestMetricSafeguardBadAnswersDoNotTrip(t *testing.T) {
	app, srv, prom := metricSetup(t)
	startGuarded(t, srv, guarded("q", ">", 0, true))
	cases := map[string]struct {
		status int
		answer string
		want   string
	}{
		"no data":  {200, vector(), "no data"},
		"several":  {200, vector("1", "2"), "returned 2 series"},
		"nan":      {200, vector("NaN"), "not a finite number"},
		"infinite": {200, scalar("+Inf"), "not a finite number"},
		"matrix":   {200, `{"status":"success","data":{"resultType":"matrix","result":[]}}`, "one series"},
		"status":   {500, vector("9"), "status 500"},
		"garbage":  {200, `<html>`, "invalid answer"},
		"failure":  {200, `{"status":"error"}`, "invalid answer"},
	}
	for name, c := range cases {
		prom.mu.Lock()
		prom.status = c.status
		prom.answers["q"] = c.answer
		prom.mu.Unlock()
		app.checkMetrics(bg)
		cur := planNow(t, app)
		if cur.State != "active" || len(cur.Checks) != 1 || cur.Checks[0].Value != nil || !strings.Contains(cur.Checks[0].Error, c.want) {
			t.Errorf("%s: %+v %+v", name, cur.State, cur.Checks)
		}
	}
}

func TestMetricSafeguardErrorsHideThePrometheusURL(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	url := strings.Replace(gone.URL, "://", "://secretuser:secretpass@", 1)
	gone.Close()
	app, srv := newTestApp(t, func(c *config.Config) { c.PrometheusURL = url })
	put(t, srv, "/api/release-templates/gradual", gradualTmpl)
	put(t, srv, "/api/flags/"+releaseFlag, `{"description":"x"}`)
	startGuarded(t, srv, guarded("q", ">", 0, true))
	app.checkMetrics(bg)
	code, body := do(t, srv, "GET", relURL("production"), "")
	if code != 200 || !strings.Contains(body, "Prometheus could not be reached") || strings.Contains(body, "secret") || strings.Contains(body, "127.0.0.1") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestMetricSafeguardEqualQueriesRunOnce(t *testing.T) {
	app, srv, prom := metricSetup(t)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	startGuarded(t, srv, guarded("shared", ">", 5, false), guarded("shared", ">", 50, true))
	if code, out := do(t, srv, "POST", relURL("staging"), `{"template":"gradual","safeguards":[`+guarded("shared", ">", 1, false)+`]}`); code != 200 {
		t.Fatal(code, out)
	}
	prom.set("shared", vector("3"))
	app.checkMetrics(bg)
	if prom.count("shared") != 1 {
		t.Fatalf("calls = %d", prom.count("shared"))
	}
	staging, err := app.currentPlan(bg, "staging", releaseFlag)
	mustNil(t, err)
	if planNow(t, app).State != "active" || staging.State != "paused" {
		t.Fatal(planNow(t, app).State, staging.State)
	}
}

func TestMetricSafeguardIgnoresAPlanThatChangedDuringTheQuery(t *testing.T) {
	for name, change := range map[string]string{"advanced": "advance", "paused": "pause", "stopped": "stop", "replaced": "replace"} {
		t.Run(name, func(t *testing.T) {
			app, srv, prom := metricSetup(t)
			startGuarded(t, srv, guarded("errors", ">", 5, true))
			prom.set("errors", vector("9"))
			var once sync.Once
			var after ReleasePlan
			prom.mu.Lock()
			prom.during = func() {
				once.Do(func() {
					if change == "replace" {
						act(t, srv, "stop", 200)
						after = startGuarded(t, srv, guarded("errors", ">", 5, true))
						return
					}
					after = act(t, srv, change, 200)
				})
			}
			prom.mu.Unlock()
			app.checkMetrics(bg)
			cur := planNow(t, app)
			if cur.ID != after.ID || cur.State != after.State || cur.Current != after.Current || cur.Reason != after.Reason {
				t.Fatalf("tripped after %s: %+v", change, cur)
			}
		})
	}
}

func TestMetricSafeguardRunsOnItsOwnTimer(t *testing.T) {
	old := metricInterval
	metricInterval = 10 * time.Millisecond
	t.Cleanup(func() { metricInterval = old })
	app, srv, prom := metricSetup(t)
	prom.set("errors", vector("9"))
	startGuarded(t, srv, guarded("errors", ">", 5, false))
	waitForCR(t, 5*time.Second, func() bool { return planNow(t, app).State == "paused" })
}

func TestCloseCancelsAHangingQuery(t *testing.T) {
	old := metricInterval
	metricInterval = 10 * time.Millisecond
	t.Cleanup(func() { metricInterval = old })
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	prom := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(prom.Close)
	t.Cleanup(func() { close(release) })
	app, err := New(config.Config{DBPath: filepath.Join(t.TempDir(), "t.db"), AdminToken: testAdminToken, PrometheusURL: prom.URL})
	mustNil(t, err)
	srv := httptest.NewServer(app.Handler())
	t.Cleanup(srv.Close)
	put(t, srv, "/api/release-templates/gradual", gradualTmpl)
	put(t, srv, "/api/flags/"+releaseFlag, `{"description":"x"}`)
	startGuarded(t, srv, guarded("slow", ">", 0, true))
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no query")
	}
	started := time.Now()
	mustNil(t, app.Close())
	if took := time.Since(started); took > 2*time.Second {
		t.Fatalf("Close took %s", took)
	}
}

func TestMetricSafeguardValidation(t *testing.T) {
	_, srv, _ := metricSetup(t)
	signalEndpoint(t, srv, "alerts")
	bad := []string{
		`{}`,
		`{"endpoint":"alerts","query":"q","op":">","value":1}`,
		`{"endpoint":"alerts","op":">"}`,
		`{"endpoint":"alerts","value":1}`,
		`{"query":"q","op":">=","value":1}`,
		`{"query":"q","value":1}`,
		`{"query":"q","op":">"}`,
		`{"query":"q","op":">","value":"NaN"}`,
		`{"query":"q","op":">","value":1e999}`,
		`{"query":"q","op":">","value":1,"filters":[{"attr":"a","op":"eq","value":1}]}`,
		`{"query":"` + strings.Repeat("a", 2001) + `","op":">","value":1}`,
		strings.Repeat(`{"query":"q","op":">","value":1},`, 20) + `{"query":"q","op":">","value":1}`,
	}
	for _, s := range bad {
		if code, out := do(t, srv, "POST", relURL("production"), `{"template":"gradual","safeguards":[`+s+`]}`); code != 400 {
			t.Errorf("%.80s = %d %s", s, code, out)
		}
	}
	ok := strings.Repeat(`{"query":"q","op":"<","value":0},`, 19) + `{"query":"` + strings.Repeat("a", 2000) + `","op":">","value":1}`
	p := startPlan(t, srv, `{"template":"gradual","safeguards":[`+ok+`]}`)
	if len(p.Safeguards) != 20 || *p.Safeguards[0].Value != 0 {
		t.Fatalf("%+v", p.Safeguards)
	}
}

func TestMetricSafeguardReasonShortensTheQuery(t *testing.T) {
	app, srv, prom := metricSetup(t)
	long := strings.Repeat("ż", 500)
	startGuarded(t, srv, guarded(long, ">", 1, false))
	prom.set(long, vector("2"))
	app.checkMetrics(bg)
	want := "safeguard query " + strings.Repeat("ż", 197) + "... returned 2, which is > 1"
	if got := planNow(t, app).Reason; got != want {
		t.Fatal(got)
	}
}

func TestQuerySafeguardNeedsPrometheus(t *testing.T) {
	_, srv := releaseSetup(t)
	code, out := do(t, srv, "POST", relURL("production"), `{"template":"gradual","safeguards":[`+guarded("q", ">", 1, false)+`]}`)
	if code != 400 || !strings.Contains(out, "BULLSHIP_PROMETHEUS_URL") {
		t.Fatalf("%d %s", code, out)
	}
}

func TestSignalSafeguardJSONIsUnchanged(t *testing.T) {
	_, srv := releaseSetup(t)
	signalEndpoint(t, srv, "alerts")
	_, out := do(t, srv, "POST", relURL("production"), `{"template":"gradual","safeguards":[{"endpoint":"alerts"}]}`)
	if !strings.Contains(out, `"safeguards":[{"endpoint":"alerts","filters":[],"rollback":false}]`) {
		t.Fatal(out)
	}
}

func TestSignalSafeguardRefusedRollbackIsRecordedOnce(t *testing.T) {
	app, srv := releaseSetup(t)
	tok := signalEndpoint(t, srv, "alerts")
	startPlan(t, srv, fmt.Sprintf(`{"template":"gradual","safeguards":`+firing+`}`, true))
	put(t, srv, "/api/environments/production/flags/"+releaseFlag, `{"enabled":false,"default":false,"rules":[]}`)
	sendSignal(t, srv, tok, "alerts", `{"status":"firing"}`)
	sendSignal(t, srv, tok, "alerts", `{"status":"firing"}`)
	if n := eventCount(t, app, "release.paused"); n != 1 {
		t.Fatalf("events = %d", n)
	}
}

func TestQuerySafeguardNeedsAnAdmin(t *testing.T) {
	app, srv, _ := metricSetup(t)
	signalEndpoint(t, srv, "alerts")
	sa, err := app.authz.CreateServiceAccount(bg, "editor-bot", "editor")
	mustNil(t, err)
	code, body := do(t, srv, "POST", fmt.Sprintf("/api/service-accounts/%d/keys", sa.ID), `{"name":"k"}`)
	if code != 200 {
		t.Fatal(code, body)
	}
	var key struct{ Token string }
	mustNil(t, json.Unmarshal([]byte(body), &key))
	start := func(safeguard string) (int, string) {
		return doAs(t, srv, key.Token, "POST", relURL("production"), `{"template":"gradual","safeguards":[`+safeguard+`]}`)
	}
	if code, out := start(guarded("q", ">", 1, false)); code != 403 {
		t.Fatalf("query: %d %s", code, out)
	}
	if code, out := start(`{"endpoint":"alerts"}`); code != 200 {
		t.Fatalf("signal: %d %s", code, out)
	}
}
