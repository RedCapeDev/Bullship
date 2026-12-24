package server

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bullship-industries/bullship/internal/config"
	"github.com/bullship-industries/bullship/internal/database"
	"github.com/bullship-industries/bullship/internal/store"
	bullship "github.com/bullship-industries/bullship/sdk/go"
)

const (
	abRules   = `"rules":[{"conditions":[],"rollout":{"percent":100},"variants":[{"value":"a","weight":500},{"value":{"b": 1},"weight":500}]}]`
	abFlag    = `{"enabled":true,"default":"off",` + abRules + `}`
	abBody    = `{"env":"production","flag":"ab","metrics":[{"key":"buy","kind":"conversion"}]}`
	abProduct = "/api/environments/production/flags/ab"
)

func experimentSetup(t *testing.T) (*App, *httptest.Server) {
	t.Helper()
	app, srv := newTestApp(t)
	put(t, srv, "/api/flags/ab", `{}`)
	put(t, srv, abProduct, abFlag)
	put(t, srv, "/api/experiments/exp", abBody)
	return app, srv
}

func want(t *testing.T, srv *httptest.Server, status int, method, path, body string) string {
	t.Helper()
	code, out := do(t, srv, method, path, body)
	if code != status {
		t.Fatalf("%s %s: %d %s, want %d", method, path, code, out, status)
	}
	return out
}

func eventsFor(app *App, id, units int, converts func(variant, i int) bool) string {
	e, _ := app.store.Experiment("exp")
	flag, _ := app.store.Get("production", e.Flag)
	b := store.ExperimentBatch{ID: fmt.Sprintf("%032x", id)}
	at := time.Now().UnixMilli()
	for i := range units {
		unit := fmt.Sprintf("u%d-%d", id, i)
		variant, _ := flag.VariantFor(0, unit)
		b.Exposures = append(b.Exposures, store.ExposureEvent{Experiment: "exp", Unit: unit, Variant: variant, At: at})
		if converts(variant, i) {
			b.Values = append(b.Values, store.ValueEvent{Experiment: "exp", Metric: "buy", Unit: unit, Value: 1, At: at})
		}
	}
	body, _ := json.Marshal(b)
	return string(body)
}

func resultsOf(t *testing.T, srv *httptest.Server) ExperimentResults {
	t.Helper()
	var out ExperimentResults
	mustNil(t, json.Unmarshal([]byte(want(t, srv, 200, "GET", "/api/experiments/exp/results", "")), &out))
	return out
}

func TestExperimentFromStartToShip(t *testing.T) {
	app, srv := experimentSetup(t)
	key := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	want(t, srv, 409, "POST", "/api/experiments/exp/ship", `{"variant":1}`)
	want(t, srv, 409, "POST", "/api/experiments/exp/stop", "")
	want(t, srv, 200, "POST", "/api/experiments/exp/start", "")
	want(t, srv, 409, "POST", "/api/experiments/exp/start", "")
	want(t, srv, 409, "PUT", "/api/experiments/exp", abBody)
	if got := resultsOf(t, srv); got.Status != resultCollecting || got.SampleRatio != 1 {
		t.Fatalf("empty results: %+v", got)
	}
	for i := range 6 {
		body := eventsFor(app, i, 500, func(variant, n int) bool { return n%10 < 1+4*variant })
		if code, out := doAs(t, srv, key, "POST", "/api/experiment-events", body); code != 204 {
			t.Fatalf("events: %d %s", code, out)
		}
	}
	got := resultsOf(t, srv)
	arms := got.Metrics[0].Arms
	if got.Status != resultBetter || len(arms) != 2 || arms[0].Units+arms[1].Units != 3000 || !arms[0].Control || arms[1].Comparison == nil ||
		math.Abs(arms[0].Mean-0.1) > 0.03 || math.Abs(arms[1].Mean-0.5) > 0.05 {
		t.Fatalf("results: %+v", got)
	}
	want(t, srv, 200, "POST", "/api/experiments/exp/stop", "")
	want(t, srv, 400, "POST", "/api/experiments/exp/ship", `{}`)
	want(t, srv, 400, "POST", "/api/experiments/exp/ship", `{"variant":2}`)
	want(t, srv, 200, "POST", "/api/experiments/exp/ship", `{"variant":1}`)
	st := stateOf(t, app, "production", "ab")
	if string(st.Rules[0].Value) != `{"b":1}` || len(st.Rules[0].Variants) != 0 || st.Rules[0].Rollout == nil {
		t.Fatalf("shipped state: %+v", st)
	}
	if e, _ := app.store.Experiment("exp"); e.Shipped == nil || *e.Shipped != 1 {
		t.Fatalf("shipped: %+v", e)
	}
	want(t, srv, 409, "POST", "/api/experiments/exp/ship", `{"variant":0}`)
	audit := want(t, srv, 200, "GET", "/api/events?limit=100", "")
	for _, typ := range []string{"created", "started", "stopped", "shipped"} {
		if !strings.Contains(audit, `"experiment.`+typ+`"`) {
			t.Errorf("no experiment.%s in the audit log", typ)
		}
	}
	if strings.Contains(audit, "salt") {
		t.Fatal("the salt is in the audit log")
	}
	want(t, srv, 200, "DELETE", "/api/experiments/exp", "")
	want(t, srv, 404, "GET", "/api/experiments/exp", "")
}

func TestExperimentPermissions(t *testing.T) {
	app, srv := experimentSetup(t)
	viewer, _ := newUser(t, app, "viewer@example.test", "viewer")
	put(t, srv, "/api/projects/hidden", `{"name":"Hidden","visibility":"private"}`)
	put(t, srv, "/api/flags/secret", `{"project":"hidden"}`)
	put(t, srv, "/api/environments/production/flags/secret", abFlag)
	put(t, srv, "/api/experiments/secret-exp", strings.Replace(abBody, `"ab"`, `"secret"`, 1))
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/api/experiments/exp", "", 200},
		{"GET", "/api/experiments/exp/results", "", 200},
		{"PUT", "/api/experiments/exp", abBody, 403},
		{"PUT", "/api/experiments/new", abBody, 403},
		{"POST", "/api/experiments/exp/start", "", 403},
		{"POST", "/api/experiments/exp/stop", "", 403},
		{"POST", "/api/experiments/exp/ship", `{"variant":0}`, 403},
		{"DELETE", "/api/experiments/exp", "", 403},
		{"GET", "/api/experiments/secret-exp", "", 404},
		{"GET", "/api/experiments/secret-exp/results", "", 404},
		{"POST", "/api/experiments/secret-exp/start", "", 404},
		{"DELETE", "/api/experiments/secret-exp", "", 404},
		{"PUT", "/api/experiments/secret-exp", abBody, 409},
		{"PUT", "/api/experiments/new", strings.Replace(abBody, `"ab"`, `"secret"`, 1), 404},
	} {
		if code, out := doUser(t, srv, viewer, c.method, c.path, c.body); code != c.want || strings.Contains(out, "hidden") {
			t.Errorf("viewer %s %s: %d %s, want %d", c.method, c.path, code, out, c.want)
		}
	}
	if _, out := doUser(t, srv, viewer, "GET", "/api/experiments", ""); !strings.Contains(out, `"exp"`) || strings.Contains(out, "secret") {
		t.Fatalf("list: %s", out)
	}
	want(t, srv, 200, "POST", "/api/experiments/exp/start", "")
	want(t, srv, 200, "POST", "/api/experiments/secret-exp/start", "")
	body := eventsFor(app, 1, 5, func(int, int) bool { return true })
	client := mkKey(t, srv, `{"name":"c","type":"client","env":"production"}`)
	scoped := mkKey(t, srv, `{"name":"h","type":"server","env":"production","projects":["hidden"]}`)
	for token, status := range map[string]int{"": 401, client: 403, testAdminToken: 403, scoped: 204} {
		if code, out := doAs(t, srv, token, "POST", "/api/experiment-events", body); code != status {
			t.Errorf("events: %d %s, want %d", code, out, status)
		}
	}
	for _, token := range []string{"", client, scoped} {
		if code, _ := doAs(t, srv, token, "GET", "/api/experiments", ""); code != 401 && code != 403 {
			t.Errorf("an SDK key read the experiments: %d", code)
		}
	}
	if got := resultsOf(t, srv); got.Metrics[0].Arms[0].Units+got.Metrics[0].Arms[1].Units != 0 {
		t.Fatalf("a key of another project wrote events: %+v", got)
	}
}

func TestExperimentShipInProtectedEnvironment(t *testing.T) {
	app, srv := experimentSetup(t)
	want(t, srv, 200, "POST", "/api/experiments/exp/start", "")
	want(t, srv, 200, "POST", "/api/experiments/exp/stop", "")
	protect(t, srv, "default", "production", 1)
	ship := func() store.Experiment {
		var e store.Experiment
		mustNil(t, json.Unmarshal([]byte(want(t, srv, 200, "POST", "/api/experiments/exp/ship", `{"variant":1}`)), &e))
		if e.ShipCR == nil || e.Shipped != nil || len(stateOf(t, app, "production", "ab").Rules[0].Variants) != 2 {
			t.Fatalf("shipped without approval: %+v", e)
		}
		want(t, srv, 409, "POST", "/api/experiments/exp/ship", `{"variant":1}`)
		return e
	}
	if code, out := crAct(t, srv, "", *ship().ShipCR, "cancel", ""); code != 200 {
		t.Fatal(code, out)
	}
	if e, _ := app.store.Experiment("exp"); e.ShipCR != nil || e.Shipped != nil {
		t.Fatalf("after the cancel: %+v", e)
	}
	approveAndApply(t, app, srv, *ship().ShipCR)
	if e, _ := app.store.Experiment("exp"); e.ShipCR != nil || e.Shipped == nil || *e.Shipped != 1 {
		t.Fatalf("after the apply: %+v", e)
	}
	if st := stateOf(t, app, "production", "ab"); string(st.Rules[0].Value) != `{"b":1}` {
		t.Fatalf("state: %+v", st)
	}
}

func TestExperimentBlocksChangeRequestsAndReleases(t *testing.T) {
	app, srv := releaseSetup(t)
	put(t, srv, "/api/environments/production/flags/"+releaseFlag, abFlag)
	put(t, srv, "/api/experiments/exp", strings.Replace(abBody, `"ab"`, `"`+releaseFlag+`"`, 1))
	want(t, srv, 200, "POST", "/api/experiments/exp/start", "")
	want(t, srv, 409, "POST", relURL("production"), `{"template":"gradual"}`)
	protect(t, srv, "default", "production", 1)
	cr := createCR(t, srv, "", crBody(releaseFlag))
	crAct(t, srv, "", cr.ID, "submit", "")
	approver, _ := newUser(t, app, "approver@example.test", "admin")
	if code, out := crAct(t, srv, approver, cr.ID, "approve", ""); code != 200 {
		t.Fatal(code, out)
	}
	crAct(t, srv, "", cr.ID, "apply", "")
	if st := stateOf(t, app, "production", releaseFlag); len(st.Rules) != 1 {
		t.Fatalf("a change request changed the rules of a running experiment: %+v", st)
	}
	want(t, srv, 200, "POST", "/api/experiments/exp/stop", "")
	unprotect(t, srv, "default", "production")
	want(t, srv, 200, "POST", relURL("production"), `{"template":"gradual"}`)
	put(t, srv, "/api/experiments/second", strings.Replace(abBody, `"ab"`, `"`+releaseFlag+`"`, 1))
	want(t, srv, 409, "POST", "/api/experiments/second/start", "")
}

func TestExperimentResultStatus(t *testing.T) {
	e := store.Experiment{State: store.ExperimentRunning, Metrics: []store.ExperimentMetric{{Key: "m", Kind: "conversion", Direction: "increase", Primary: true}}}
	mustNil(t, json.Unmarshal([]byte(`[{"value":1,"weight":500},{"value":2,"weight":500}]`), &e.Variants))
	for name, c := range map[string]struct {
		units     [2]int64
		converted [2]int64
		direction string
		want      string
	}{
		"few units":  {[2]int64{50, 50}, [2]int64{5, 6}, "increase", resultCollecting},
		"same":       {[2]int64{5000, 5000}, [2]int64{500, 505}, "increase", resultNoDifference},
		"better":     {[2]int64{5000, 5000}, [2]int64{500, 900}, "increase", resultBetter},
		"worse":      {[2]int64{5000, 5000}, [2]int64{900, 500}, "increase", resultWorse},
		"fewer good": {[2]int64{5000, 5000}, [2]int64{900, 500}, "decrease", resultBetter},
		"bad split":  {[2]int64{5000, 4000}, [2]int64{500, 900}, "increase", resultBadRatio},
	} {
		e.Metrics[0].Direction = c.direction
		var totals []store.ExperimentTotal
		for v := range 2 {
			n := float64(c.converted[v])
			totals = append(totals, store.ExperimentTotal{Metric: store.ExposureMetric, Variant: v, Units: c.units[v]},
				store.ExperimentTotal{Metric: 0, Variant: v, Converted: c.converted[v], Sum: n, SumSq: n})
		}
		if got := experimentResults(e, totals, 0); got.Status != c.want {
			t.Errorf("%s: %s, want %s", name, got.Status, c.want)
		}
	}
}

func TestExperimentBackupRestore(t *testing.T) {
	app, srv := experimentSetup(t)
	want(t, srv, 200, "POST", "/api/experiments/exp/start", "")
	key := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	if code, out := doAs(t, srv, key, "POST", "/api/experiment-events", eventsFor(app, 1, 40, func(int, int) bool { return true })); code != 204 {
		t.Fatal(code, out)
	}
	before := want(t, srv, 200, "GET", "/api/experiments/exp/results", "")
	backup := filepath.Join(t.TempDir(), "backup.db")
	mustNil(t, database.Backup(app.cfg.DBPath, backup))
	cfg := config.Config{DBPath: filepath.Join(t.TempDir(), "r.db"), AdminToken: testAdminToken}
	mustNil(t, database.StageRestore(cfg.DBPath, backup))
	restored, err := New(cfg)
	mustNil(t, err)
	defer restored.Close()
	other := httptest.NewServer(restored.Handler())
	defer other.Close()
	if after := want(t, other, 200, "GET", "/api/experiments/exp/results", ""); after != before {
		t.Fatalf("before %s\nafter %s", before, after)
	}
}

func TestExperimentWithTheGoSDK(t *testing.T) {
	_, srv := experimentSetup(t)
	want(t, srv, 200, "POST", "/api/experiments/exp/start", "")
	key := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	client, err := bullship.New(bg, bullship.Options{URL: srv.URL, Key: key, Env: "production"})
	mustNil(t, err)
	defer client.Close()
	select {
	case <-client.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("client not ready")
	}
	units, converted := [2]int64{}, [2]int64{}
	for i := range 700 {
		user := map[string]any{"userId": i}
		value, _, _ := client.Value("ab", user)
		variant := 0
		if string(value) == `{"b":1}` {
			variant = 1
		}
		units[variant]++
		if i%3 == 0 {
			client.Track("buy", user, 1)
			converted[variant]++
		}
	}
	mustNil(t, client.Close())
	got := resultsOf(t, srv)
	for i, arm := range got.Metrics[0].Arms {
		if arm.Units != units[i] || arm.Converted != converted[i] {
			t.Errorf("variant %d: %d units and %d converted, want %d and %d", i, arm.Units, arm.Converted, units[i], converted[i])
		}
	}
	if got.Mismatched != 0 {
		t.Errorf("%d mismatched", got.Mismatched)
	}
}

func TestExperimentStreamEvent(t *testing.T) {
	app, srv := experimentSetup(t)
	want(t, srv, 200, "POST", "/api/experiments/exp/start", "")
	server := mkKey(t, srv, `{"name":"s","type":"server","env":"production"}`)
	client := mkKey(t, srv, `{"name":"c","type":"client","env":"production"}`)
	flag, _ := app.store.Get("production", "ab")
	variant, _ := flag.VariantFor(0, "42")
	flags := `event: flags` + "\n" + `data: {"ab":` + string(flag.Rules[0].Variants[variant].Value) + "}\n\n"
	flags = strings.Replace(flags, `{"b": 1}`, `{"b":1}`, 1)
	experiments := fmt.Sprintf("event: experiments\ndata: {\"ab\":{\"experiment\":\"exp\",\"unit\":\"42\",\"variant\":%d,\"metrics\":[\"buy\"]}}\n\n", variant)
	for name, c := range map[string]struct{ token, header, want string }{
		"server key with the header":    {server, "1", experiments + flags},
		"server key without the header": {server, "", flags},
		"client key with the header":    {client, "1", flags},
	} {
		headers := map[string]string{"Bullship-Context": base64.StdEncoding.EncodeToString([]byte(`{"userId":"42"}`))}
		if c.header != "" {
			headers["Bullship-Experiments"] = c.header
		}
		res := rawReq(t, srv, "GET", "/api/environments/production/stream", c.token, headers)
		got := make([]byte, len(c.want))
		_, err := io.ReadFull(res.Body, got)
		res.Body.Close()
		if err != nil || string(got) != c.want {
			t.Errorf("%s: err %v\n got %q\nwant %q", name, err, got, c.want)
		}
	}
}
