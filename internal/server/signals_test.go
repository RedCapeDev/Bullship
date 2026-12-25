package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
)

func alertJSON(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/alertmanager.json")
	mustNil(t, err)
	return string(raw)
}

func loadAlert(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	mustNil(t, json.Unmarshal([]byte(alertJSON(t)), &m))
	return m
}

func mkEndpoint(t *testing.T, srv *httptest.Server, key string) string {
	t.Helper()
	code, body := do(t, srv, "PUT", "/api/signal-endpoints/"+key, `{"name":"`+key+`"}`)
	if code != 200 {
		t.Fatalf("mkEndpoint: %d %s", code, body)
	}
	var out struct{ Token string }
	mustNil(t, json.Unmarshal([]byte(body), &out))
	return out.Token
}

func seedKillSwitch(t *testing.T, a *App, srv *httptest.Server, saRole string) int64 {
	t.Helper()
	put(t, srv, "/api/environments/production", `{"name":"Production"}`)
	put(t, srv, "/api/flags/kill-switch", `{"description":"stop the world"}`)
	put(t, srv, "/api/environments/production/flags/kill-switch", `{"enabled":true,"default":true,"rules":[]}`)
	sa, err := a.authz.CreateServiceAccount(context.Background(), "killswitch-bot", saRole)
	mustNil(t, err)
	return sa.ID
}

func actionSetBody(saID int64, cooldown int) string {
	return fmt.Sprintf(`{"name":"Kill checkout","endpoint":"alertmanager","enabled":true,"cooldown_seconds":%d,"service_account_id":%d,
	 "filters":[{"attr":"status","op":"eq","value":"firing"},{"attr":"commonLabels.severity","op":"eq","value":"critical"}],
	 "actions":[{"type":"disable_flag","project":"default","env":"production","flag":"kill-switch"}]}`, cooldown, saID)
}

func killSwitchOn(t *testing.T, a *App) bool {
	t.Helper()
	f, ok := a.store.Get("production", "kill-switch")
	if !ok {
		t.Fatal("kill-switch missing")
	}
	return f.Enabled
}

func TestFlatten(t *testing.T) {
	got := flatten(loadAlert(t))
	want := map[string]any{
		"status": "firing", "commonLabels.severity": "critical",
		"alerts.0.labels.service": "checkout", "alerts.0.fingerprint": "a1b2c3",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("flatten[%q] = %v, want %v", k, got[k], v)
		}
	}
	if _, ok := got["alerts"]; ok {
		t.Error("intermediate path must not be a key")
	}
	if n := len(flatten(map[string]any{"a": map[string]any{}, "b": []any{}})); n != 0 {
		t.Errorf("empty containers produced %d entries", n)
	}
	if n := len(flatten("scalar")); n != 0 {
		t.Errorf("scalar root produced %d entries", n)
	}
	nested := flatten(map[string]any{"a": []any{1.0, []any{"x", map[string]any{"b": nil}}}})
	if v, ok := nested["a.1.1.b"]; nested["a.0"] != 1.0 || nested["a.1.0"] != "x" || !ok || v != nil {
		t.Errorf("nested arrays: %v", nested)
	}
}

func TestFiltersMatch(t *testing.T) {
	p := loadAlert(t)
	c := func(attr, op string, v any) eval.Condition { return eval.Condition{Attr: attr, Op: op, Value: v} }
	cases := []struct {
		name    string
		filters []eval.Condition
		want    bool
	}{
		{"empty matches all", nil, true},
		{"status eq", []eval.Condition{c("status", "eq", "firing")}, true},
		{"AND, one fails", []eval.Condition{c("status", "eq", "firing"), c("commonLabels.severity", "eq", "warning")}, false},
		{"indexed path", []eval.Condition{c("alerts.0.labels.service", "in", []any{"checkout", "cart"})}, true},
		{"contains", []eval.Condition{c("commonAnnotations.summary", "contains", "5xx")}, true},
		{"missing path", []eval.Condition{c("alerts.1.status", "eq", "firing")}, false},
	}
	for _, tc := range cases {
		if got := filtersMatch(tc.filters, p); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSignalEndpointTokenShownOnce(t *testing.T) {
	a, srv := newTestApp(t)
	code, body := do(t, srv, "PUT", "/api/signal-endpoints/alertmanager", `{"name":"Alertmanager"}`)
	if code != 200 {
		t.Fatalf("create: %d %s", code, body)
	}
	var created struct{ Key, Token string }
	mustNil(t, json.Unmarshal([]byte(body), &created))
	if !strings.HasPrefix(created.Token, "bs_sig_") || len(created.Token) != len("bs_sig_")+64 {
		t.Fatalf("token = %q", created.Token)
	}
	_, again := do(t, srv, "PUT", "/api/signal-endpoints/alertmanager", `{"name":"AM renamed"}`)
	if strings.Contains(again, "token") {
		t.Fatalf("rename leaked a token: %s", again)
	}
	if code, _ := doAs(t, srv, created.Token, "POST", "/api/signals/alertmanager", `{}`); code != 202 {
		t.Fatalf("token stopped working after rename: %d", code)
	}
	_, list := do(t, srv, "GET", "/api/signal-endpoints", "")
	if strings.Contains(list, created.Token) || strings.Contains(list, "token_hash") || !strings.Contains(list, "AM renamed") {
		t.Fatalf("list = %s", list)
	}
	var stored string
	mustNil(t, a.db.QueryRow(`SELECT token_hash FROM signal_endpoints WHERE key='alertmanager'`).Scan(&stored))
	if stored != hashToken(created.Token) || strings.Contains(stored, created.Token) {
		t.Fatalf("stored = %q", stored)
	}
	events, err := a.store.Events(store.EventQuery{Limit: 50})
	mustNil(t, err)
	for _, e := range events {
		if strings.Contains(string(e.Data)+string(e.Before), "bs_sig_") || strings.Contains(string(e.Data), stored) {
			t.Fatalf("event leaks the token: %+v", e)
		}
	}
	if code, _ := do(t, srv, "PUT", "/api/signal-endpoints/Bad_Key", `{"name":"x"}`); code != 400 {
		t.Fatalf("bad key: %d", code)
	}
}

func TestSignalAuthIsUniform401(t *testing.T) {
	_, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	other := mkEndpoint(t, srv, "other")
	bodies := map[string]bool{}
	for name, c := range map[string]struct{ path, token, body string }{
		"no token":               {"/api/signals/alertmanager", "", `{}`},
		"wrong token":            {"/api/signals/alertmanager", "bs_sig_nope", `{}`},
		"other's token":          {"/api/signals/alertmanager", other, `{}`},
		"unknown ep":             {"/api/signals/ghost", tok, `{}`},
		"unknown ep, no token":   {"/api/signals/ghost", "", `{}`},
		"admin token":            {"/api/signals/alertmanager", testAdminToken, `{}`},
		"admin token, unknown":   {"/api/signals/ghost", testAdminToken, `{}`},
		"wrong token, bad body":  {"/api/signals/alertmanager", "bs_sig_nope", `[`},
		"wrong token, oversized": {"/api/signals/alertmanager", "bs_sig_nope", strings.Repeat("x", 70<<10)},
	} {
		code, body := doAs(t, srv, c.token, "POST", c.path, c.body)
		if code != 401 {
			t.Errorf("%s: %d, want 401", name, code)
		}
		bodies[body] = true
	}
	if len(bodies) != 1 {
		t.Errorf("401 answers differ: %v", bodies)
	}
	if code, _ := doAs(t, srv, tok, "POST", "/api/signals/alertmanager", `{}`); code != 202 {
		t.Fatalf("valid: %d", code)
	}
}

func TestSignalBodyRules(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	big := `{"pad":"` + strings.Repeat("x", 64<<10) + `"}`
	for name, body := range map[string]string{
		"oversized": big, "empty": "", "invalid": `{`, "array": `[]`, "scalar": `3`, "null": `null`, "trailing": `{} {}`,
	} {
		if code, _ := doAs(t, srv, tok, "POST", "/api/signals/alertmanager", body); code != 400 {
			t.Errorf("%s: %d, want 400", name, code)
		}
	}
	recs, err := a.Signals("alertmanager", 100)
	mustNil(t, err)
	if len(recs) != 0 {
		t.Fatalf("rejected bodies stored: %d", len(recs))
	}
	exact := `{"pad":"` + strings.Repeat("x", 64<<10-10) + `"}`
	if code, _ := doAs(t, srv, tok, "POST", "/api/signals/alertmanager", exact); code != 202 {
		t.Fatalf("body of exactly 64 KiB: %d", code)
	}
}

func TestSignalRetentionKeepsLast100(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	other := mkEndpoint(t, srv, "other")
	doAs(t, srv, other, "POST", "/api/signals/other", `{"keep":1}`)
	for i := range 105 {
		doAs(t, srv, tok, "POST", "/api/signals/alertmanager", fmt.Sprintf(`{"n":%d}`, i))
	}
	recs, err := a.Signals("alertmanager", 500)
	mustNil(t, err)
	if len(recs) != 100 || string(recs[0].Payload) != `{"n":104}` || string(recs[99].Payload) != `{"n":5}` {
		t.Fatalf("got %d, first %s", len(recs), recs[0].Payload)
	}
	if recs, _ := a.Signals("other", 100); len(recs) != 1 {
		t.Fatalf("other endpoint lost its payload: %d", len(recs))
	}
	_, body := do(t, srv, "GET", "/api/signal-endpoints/alertmanager/signals", "")
	if !strings.Contains(body, `"n":104`) {
		t.Fatalf("route body = %s", body)
	}
	if code, _ := do(t, srv, "GET", "/api/signal-endpoints/ghost/signals", ""); code != 404 {
		t.Fatalf("unknown endpoint: %d", code)
	}
}

func TestOnSignalHookReceivesPayload(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	var order []string
	var got map[string]any
	a.OnSignal(func(_ context.Context, ep string, p map[string]any) { order, got = append(order, "first "+ep), p })
	a.OnSignal(func(context.Context, string, map[string]any) { order = append(order, "second") })
	doAs(t, srv, tok, "POST", "/api/signals/alertmanager", `{"status":"firing"}`)
	if strings.Join(order, ",") != "first alertmanager,second" || got["status"] != "firing" {
		t.Fatalf("hooks got %v %v", order, got)
	}
}

func TestDeleteSignalEndpoint(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	doAs(t, srv, tok, "POST", "/api/signals/alertmanager", `{}`)
	if code, body := do(t, srv, "DELETE", "/api/signal-endpoints/alertmanager", ""); code != 200 {
		t.Fatalf("delete: %d %s", code, body)
	}
	if code, _ := do(t, srv, "DELETE", "/api/signal-endpoints/alertmanager", ""); code != 404 {
		t.Fatalf("again: %d", code)
	}
	var n int
	mustNil(t, a.db.QueryRow(`SELECT count(*) FROM signals`).Scan(&n))
	if n != 0 {
		t.Fatalf("payloads left: %d", n)
	}
	if code, _ := doAs(t, srv, tok, "POST", "/api/signals/alertmanager", `{}`); code != 401 {
		t.Fatalf("deleted endpoint: %d", code)
	}
}

func TestSignalManagementIsAdminOnly(t *testing.T) {
	a, srv := newTestApp(t)
	saToken := func(name, role string) string {
		sa, err := a.authz.CreateServiceAccount(context.Background(), name, role)
		mustNil(t, err)
		code, body := do(t, srv, "POST", fmt.Sprintf("/api/service-accounts/%d/keys", sa.ID), `{"name":"`+name+`"}`)
		if code != 200 {
			t.Fatalf("key: %d %s", code, body)
		}
		var out struct{ Token string }
		mustNil(t, json.Unmarshal([]byte(body), &out))
		return out.Token
	}
	editor := saToken("editor-bot", "editor")
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/signal-endpoints"},
		{"PUT", "/api/signal-endpoints/x"},
		{"POST", "/api/signal-endpoints/x/rotate"},
		{"DELETE", "/api/signal-endpoints/x"},
		{"GET", "/api/signal-endpoints/x/signals"},
		{"GET", "/api/action-sets"},
		{"PUT", "/api/action-sets/x"},
		{"DELETE", "/api/action-sets/x"},
		{"GET", "/api/action-sets/x/runs"},
		{"POST", "/api/action-sets/x/check"},
	} {
		if code, _ := doAs(t, srv, editor, c.method, c.path, `{}`); code != 403 {
			t.Errorf("%s %s as editor: %d, want 403", c.method, c.path, code)
		}
		if code, _ := doAs(t, srv, "", c.method, c.path, `{}`); code != 401 {
			t.Errorf("%s %s without token: %d, want 401", c.method, c.path, code)
		}
	}
	if code, _ := doAs(t, srv, saToken("admin-bot", "admin"), "GET", "/api/signal-endpoints", ""); code != 200 {
		t.Errorf("admin service account: %d", code)
	}
}

func TestAlertmanagerSignalFlipsKillSwitch(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/action-sets/kill-checkout", actionSetBody(sa, 0))

	code, body := doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alertJSON(t))
	if code != 202 || !strings.Contains(body, `"fired":["kill-checkout"]`) {
		t.Fatalf("%d %s", code, body)
	}
	if killSwitchOn(t, a) {
		t.Fatal("kill-switch still enabled")
	}
	_, runs := do(t, srv, "GET", "/api/action-sets/kill-checkout/runs", "")
	if !strings.Contains(runs, `"status":"ok"`) || !strings.Contains(runs, `"changed":true`) {
		t.Fatalf("runs = %s", runs)
	}
	events, err := a.store.Events(store.EventQuery{Limit: 50})
	mustNil(t, err)
	var runEvent, stateEvent bool
	for _, e := range events {
		if e.ActorType == "action" && e.ActorID == "kill-checkout" {
			runEvent = runEvent || e.Type == "action.run"
			stateEvent = stateEvent || (e.Type == "state.updated" && e.Flag == "kill-switch")
		}
	}
	if !runEvent || !stateEvent {
		t.Fatalf("audit: run=%v state=%v", runEvent, stateEvent)
	}
}

func TestActionEnablesProtectedFlagAndKeepsItsRules(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/environments/production/flags/kill-switch",
		`{"enabled":false,"default":false,"rules":[{"conditions":[{"attr":"a","op":"eq","value":"b"}],"value":true}]}`)
	put(t, srv, "/api/projects/default/environments/production/change-requests", `{"enabled":true,"required_approvals":1}`)
	put(t, srv, "/api/action-sets/s", strings.Replace(actionSetBody(sa, 0), "disable_flag", "enable_flag", 1))
	if code, _ := do(t, srv, "PUT", "/api/environments/production/flags/kill-switch", `{"enabled":true}`); code != 409 {
		t.Fatalf("environment is not protected: %d", code)
	}
	doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alertJSON(t))
	st, ok := a.store.StateOf("production", "kill-switch")
	if !ok || !st.Enabled || len(st.Rules) != 1 || string(st.Default) != "false" {
		t.Fatalf("state = %+v", st)
	}
}

func TestActionSetFilterMismatchAndDisabled(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/action-sets/kill-checkout", actionSetBody(sa, 0))
	resolved := strings.Replace(alertJSON(t), `"status": "firing"`, `"status": "resolved"`, 1)
	if _, body := doAs(t, srv, tok, "POST", "/api/signals/alertmanager", resolved); !strings.Contains(body, `"fired":[]`) {
		t.Fatalf("body = %s", body)
	}
	if !killSwitchOn(t, a) {
		t.Fatal("filter mismatch fired")
	}
	put(t, srv, "/api/action-sets/kill-checkout", strings.Replace(actionSetBody(sa, 0), `"enabled":true`, `"enabled":false`, 1))
	doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alertJSON(t))
	if !killSwitchOn(t, a) {
		t.Fatal("disabled set fired")
	}
	if runs, _ := a.ActionRuns("kill-checkout", 10); len(runs) != 0 {
		t.Fatalf("suppressed sets recorded runs: %+v", runs)
	}
}

func TestCooldownFiresOnceUnderConcurrency(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/action-sets/kill-checkout", actionSetBody(sa, 60))
	a.sched.Stop()
	now := time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return now }
	alert := alertJSON(t)
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alert)
		}()
	}
	wg.Wait()
	runs, err := a.ActionRuns("kill-checkout", 100)
	mustNil(t, err)
	if len(runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(runs))
	}
	put(t, srv, "/api/action-sets/kill-checkout", actionSetBody(sa, 60))
	var sets []ActionSet
	getJSON(t, srv, "/api/action-sets", &sets)
	if len(sets) != 1 || sets[0].LastFiredAt == nil || !sets[0].LastFiredAt.Equal(now) {
		t.Fatalf("PUT lost last_fired_at: %+v", sets)
	}
	a.now = func() time.Time { return now.Add(59 * time.Second) }
	doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alert)
	a.now = func() time.Time { return now.Add(61 * time.Second) }
	doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alert)
	if runs, _ = a.ActionRuns("kill-checkout", 100); len(runs) != 2 {
		t.Fatalf("after cooldown runs = %d, want 2", len(runs))
	}
}

func TestFailedActionIsRecordedAndOthersStillRun(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	viewer, err := a.authz.CreateServiceAccount(context.Background(), "viewer-bot", "viewer")
	mustNil(t, err)
	_, err = a.db.Exec(`INSERT INTO action_sets(key,name,endpoint,filters,actions,service_account_id,cooldown_seconds,enabled)
		VALUES('revoked','r','alertmanager','[]','[{"type":"disable_flag","project":"default","env":"production","flag":"kill-switch"}]',?,0,1)`, viewer.ID)
	mustNil(t, err)
	two := `{"name":"two","endpoint":"alertmanager","enabled":true,"service_account_id":` + strconv.FormatInt(sa, 10) + `,"filters":[],"actions":[
		{"type":"disable_flag","project":"default","env":"production","flag":"ghost"},
		{"type":"disable_flag","project":"default","env":"gone","flag":"kill-switch"},
		{"type":"disable_flag","project":"other","env":"production","flag":"kill-switch"},
		{"type":"disable_flag","project":"default","env":"production","flag":"kill-switch"}]}`
	put(t, srv, "/api/action-sets/two", two)

	if code, _ := doAs(t, srv, tok, "POST", "/api/signals/alertmanager", `{"x":1}`); code != 202 {
		t.Fatalf("signal: %d", code)
	}
	if killSwitchOn(t, a) {
		t.Fatal("last action did not run after earlier ones failed")
	}
	r, err := a.ActionRuns("revoked", 10)
	mustNil(t, err)
	if len(r) != 1 || r[0].Status != "failed" || !strings.Contains(r[0].Results[0].Error, "forbidden") {
		t.Fatalf("revoked run = %+v", r)
	}
	r, err = a.ActionRuns("two", 10)
	mustNil(t, err)
	if len(r) != 1 || r[0].Status != "failed" || len(r[0].Results) != 4 {
		t.Fatalf("two run = %+v", r)
	}
	for i, result := range r[0].Results {
		if failed := i < 3; failed != (result.Error != "") || failed == result.Changed {
			t.Errorf("result %d = %+v", i, result)
		}
	}

	mustNil(t, a.authz.DeleteServiceAccount(context.Background(), sa))
	if code, _ := doAs(t, srv, tok, "POST", "/api/signals/alertmanager", `{"x":1}`); code != 202 {
		t.Fatalf("signal after account delete: %d", code)
	}
	r, err = a.ActionRuns("two", 10)
	mustNil(t, err)
	if len(r) != 2 || r[0].Status != "failed" || !strings.Contains(r[0].Results[3].Error, "no longer exists") {
		t.Fatalf("run without account = %+v", r)
	}
}

func TestActionSetProblemsAndCheck(t *testing.T) {
	a, srv := newTestApp(t)
	mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/environments/spare", `{}`)
	body := strings.Replace(actionSetBody(sa, 60), `"actions":[`, `"actions":[{"type":"enable_flag","project":"default","env":"spare","flag":"kill-switch"},`, 1)
	put(t, srv, "/api/action-sets/s", body)
	problems := func() []ActionProblem {
		t.Helper()
		code, out := do(t, srv, "GET", "/api/action-sets", "")
		var sets []ActionSetView
		if err := json.Unmarshal([]byte(out), &sets); code != 200 || err != nil || len(sets) != 1 || sets[0].Problems == nil {
			t.Fatalf("list: %d %s", code, out)
		}
		return sets[0].Problems
	}
	check := func(payload string) ActionSetCheck {
		t.Helper()
		code, out := do(t, srv, "POST", "/api/action-sets/s/check", `{"payload":`+payload+`}`)
		var got ActionSetCheck
		if err := json.Unmarshal([]byte(out), &got); code != 200 || err != nil {
			t.Fatalf("check: %d %s", code, out)
		}
		return got
	}
	if got := problems(); len(got) != 0 {
		t.Fatalf("problems of a working set: %+v", got)
	}
	matched := func(c ActionSetCheck) []bool {
		out := []bool{}
		for _, f := range c.Filters {
			out = append(out, f.Matches)
		}
		return out
	}
	if got := check(alertJSON(t)); !got.Matches || !slices.Equal(matched(got), []bool{true, true}) || got.Filters[0].Attr != "status" || len(got.Problems) != 0 {
		t.Errorf("matching payload: %+v", got)
	}
	if got := check(`{"status":"firing"}`); got.Matches || !slices.Equal(matched(got), []bool{true, false}) {
		t.Errorf("other payload: %+v", got)
	}
	runs, err := a.ActionRuns("s", 10)
	mustNil(t, err)
	events, err := a.store.Events(store.EventQuery{Type: "action.run"})
	mustNil(t, err)
	sets, err := a.ActionSets(bg)
	mustNil(t, err)
	if !killSwitchOn(t, a) || len(runs) != 0 || len(events) != 0 || sets[0].LastFiredAt != nil {
		t.Errorf("a check ran the set: runs %+v, events %+v, fired %v", runs, events, sets[0].LastFiredAt)
	}
	for path, body := range map[string]string{"s": `{}`, "ghost": `{"payload":{}}`} {
		want := map[string]int{"s": 400, "ghost": 404}[path]
		if code, _ := do(t, srv, "POST", "/api/action-sets/"+path+"/check", body); code != want {
			t.Errorf("check of %s with %s: %d, want %d", path, body, code, want)
		}
	}

	if code, _ := do(t, srv, "DELETE", "/api/environments/spare", ""); code != 200 {
		t.Fatalf("delete environment: %d", code)
	}
	if got := problems(); len(got) != 1 || got[0].Action.Env != "spare" || !strings.Contains(got[0].Error, "environment spare") {
		t.Errorf("without the environment: %+v", got)
	}
	if code, _ := do(t, srv, "DELETE", "/api/flags/kill-switch", ""); code != 200 {
		t.Fatalf("delete flag: %d", code)
	}
	if got := problems(); len(got) != 2 || !strings.Contains(got[1].Error, "flag kill-switch") {
		t.Errorf("without the flag: %+v", got)
	}
	viewer := auth.ServiceAccountUpdate{RootRole: stringPtr("viewer")}
	_, err = a.authz.UpdateServiceAccount(bg, sa, viewer)
	mustNil(t, err)
	if got := problems(); len(got) != 2 || !strings.Contains(got[0].Error, "forbidden") {
		t.Errorf("without the permission: %+v", got)
	}
	mustNil(t, a.authz.DeleteServiceAccount(bg, sa))
	if got := check(alertJSON(t)); !got.Matches || len(got.Problems) != 2 || !strings.Contains(got.Problems[0].Error, "no longer exists") {
		t.Errorf("without the account: %+v", got)
	}
	if code, _ := do(t, srv, "PUT", "/api/action-sets/s", body); code != 400 {
		t.Errorf("save a broken set as enabled: %d, want 400", code)
	}
	put(t, srv, "/api/action-sets/s", strings.Replace(body, `"enabled":true`, `"enabled":false`, 1))
}

func TestNoopWhenAlreadyInTargetState(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/environments/production/flags/kill-switch", `{"enabled":false,"default":true,"rules":[]}`)
	before, _ := a.store.StateOf("production", "kill-switch")
	put(t, srv, "/api/action-sets/kill-checkout", actionSetBody(sa, 0))
	doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alertJSON(t))
	r, err := a.ActionRuns("kill-checkout", 10)
	mustNil(t, err)
	if len(r) != 1 || r[0].Status != "ok" || r[0].Results[0].Changed {
		t.Fatalf("run = %+v", r)
	}
	if after, _ := a.store.StateOf("production", "kill-switch"); after.Version != before.Version {
		t.Fatalf("version moved %d -> %d", before.Version, after.Version)
	}
}

func TestActionRunsKeepTheNewest100OfEachSet(t *testing.T) {
	a, srv := newTestApp(t)
	tok := mkEndpoint(t, srv, "alertmanager")
	quiet := mkEndpoint(t, srv, "quiet")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/action-sets/busy", actionSetBody(sa, 0))
	put(t, srv, "/api/action-sets/rare", strings.Replace(actionSetBody(sa, 0), `"alertmanager"`, `"quiet"`, 1))
	doAs(t, srv, quiet, "POST", "/api/signals/quiet", alertJSON(t))
	for range 103 {
		if code, body := doAs(t, srv, tok, "POST", "/api/signals/alertmanager", alertJSON(t)); code != 202 {
			t.Fatalf("signal: %d %s", code, body)
		}
	}
	for set, want := range map[string]int{"busy": 100, "rare": 1} {
		var stored int
		if err := a.db.QueryRow(`SELECT count(*) FROM action_runs WHERE action_set=?`, set).Scan(&stored); err != nil || stored != want {
			t.Fatalf("%s: %d stored runs, want %d, err %v", set, stored, want, err)
		}
	}
	runs, err := a.ActionRuns("busy", 100)
	if err != nil || len(runs) != 100 || runs[0].ID-runs[99].ID < 99 {
		t.Fatalf("%d runs, err %v", len(runs), err)
	}
}

func TestActionSetValidation(t *testing.T) {
	a, srv := newTestApp(t)
	mkEndpoint(t, srv, "alertmanager")
	admin := seedKillSwitch(t, a, srv, "admin")
	viewer, err := a.authz.CreateServiceAccount(context.Background(), "viewer-bot", "viewer")
	mustNil(t, err)
	ok := actionSetBody(admin, 0)
	for name, body := range map[string]string{
		"unknown endpoint":          strings.Replace(ok, `"alertmanager"`, `"ghost"`, 1),
		"no actions":                strings.Replace(ok, `"actions":[`, `"actions":[],"x":[`, 1),
		"bad type":                  strings.Replace(ok, "disable_flag", "delete_flag", 1),
		"bad operator":              strings.Replace(ok, `"op":"eq"`, `"op":"like"`, 1),
		"empty attribute":           strings.Replace(ok, `"attr":"status"`, `"attr":""`, 1),
		"empty flag":                strings.Replace(ok, `"flag":"kill-switch"`, `"flag":""`, 1),
		"negative cooldown":         actionSetBody(admin, -1),
		"unknown account":           actionSetBody(99999, 0),
		"account lacks state.write": actionSetBody(viewer.ID, 0),
	} {
		if code, _ := do(t, srv, "PUT", "/api/action-sets/s", body); code != 400 {
			t.Errorf("%s: %d, want 400", name, code)
		}
	}
	if code, _ := do(t, srv, "PUT", "/api/action-sets/Bad_Key", ok); code != 400 {
		t.Errorf("bad key: %d", code)
	}
	if code, _ := do(t, srv, "GET", "/api/action-sets/s/runs", ""); code != 404 {
		t.Errorf("runs of unknown set: %d", code)
	}
	if code, _ := do(t, srv, "DELETE", "/api/action-sets/s", ""); code != 404 {
		t.Errorf("delete unknown set: %d", code)
	}
}

func TestDeleteEndpointWithActionSetsConflicts(t *testing.T) {
	a, srv := newTestApp(t)
	mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, a, srv, "admin")
	put(t, srv, "/api/action-sets/kill-checkout", actionSetBody(sa, 0))
	if code, _ := do(t, srv, "DELETE", "/api/signal-endpoints/alertmanager", ""); code != 409 {
		t.Fatalf("got %d, want 409", code)
	}
	if code, body := do(t, srv, "DELETE", "/api/action-sets/kill-checkout", ""); code != 200 {
		t.Fatalf("delete set: %d %s", code, body)
	}
	if code, _ := do(t, srv, "DELETE", "/api/signal-endpoints/alertmanager", ""); code != 200 {
		t.Fatalf("after set delete: %d", code)
	}
}

func TestSignalTokenRotation(t *testing.T) {
	a, srv := newTestApp(t)
	first := mkEndpoint(t, srv, "alertmanager")
	const path = "/api/signal-endpoints/alertmanager"
	rotate := func(body string) string {
		t.Helper()
		code, out := do(t, srv, "POST", path+"/rotate", body)
		var got struct{ Token string }
		if err := json.Unmarshal([]byte(out), &got); code != 200 || err != nil || !strings.HasPrefix(got.Token, signalTokenPrefix) {
			t.Fatalf("rotate: %d %s", code, out)
		}
		return got.Token
	}
	send := func(token string, want int) {
		t.Helper()
		if code, body := doAs(t, srv, token, "POST", "/api/signals/alertmanager", `{}`); code != want {
			t.Fatalf("signal: %d %s, want %d", code, body, want)
		}
	}
	second := rotate("")
	send(first, 401)
	send(second, 202)

	third := rotate(`{"keep_old_seconds":60}`)
	send(second, 202)
	send(third, 202)
	put(t, srv, path, `{"name":"Renamed"}`)
	send(second, 202)
	send(first, 401)
	if _, list := do(t, srv, "GET", "/api/signal-endpoints", ""); !strings.Contains(list, "old_token_until") || strings.Contains(list, "hash") {
		t.Fatalf("list during the overlap: %s", list)
	}

	_, err := a.db.Exec(`UPDATE signal_endpoints SET old_token_until=old_token_until-61000`)
	mustNil(t, err)
	send(second, 401)
	send(third, 202)
	if _, list := do(t, srv, "GET", "/api/signal-endpoints", ""); strings.Contains(list, "old_token_until") {
		t.Fatalf("list after the overlap: %s", list)
	}

	fourth := rotate(`{"keep_old_seconds":60}`)
	fifth := rotate("")
	for _, token := range []string{second, third, fourth} {
		send(token, 401)
	}
	send(fifth, 202)

	for _, body := range []string{`{"keep_old_seconds":-1}`, `{"keep_old_seconds":604801}`, `{"keep_old_seconds":9223372036854775807}`} {
		if code, out := do(t, srv, "POST", path+"/rotate", body); code != 400 {
			t.Errorf("%s: %d %s", body, code, out)
		}
	}
	send(fifth, 202)
	if code, _ := do(t, srv, "POST", "/api/signal-endpoints/ghost/rotate", ""); code != 404 {
		t.Fatalf("unknown endpoint: %d", code)
	}
	_, events := do(t, srv, "GET", "/api/events", "")
	if !strings.Contains(events, "signal_endpoint.rotated") || strings.Contains(events, signalTokenPrefix) || strings.Contains(events, hashToken(fifth)) {
		t.Fatalf("events: %s", events)
	}
}
