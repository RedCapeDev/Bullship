package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
)

const gradualTmpl = `{"name":"Gradual","milestones":[
 {"name":"1%","rules":[{"conditions":[],"value":true,"rollout":{"percent":1}}],"advance_after":"1h"},
 {"name":"10%","rules":[{"conditions":[],"value":true,"rollout":{"percent":10}}],"advance_after":"24h"},
 {"name":"100%","rules":[{"conditions":[],"value":true}]}]}`

const releaseFlag = "new-checkout"

func TestTemplateCRUD(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/release-templates/gradual", gradualTmpl)
	code, body := do(t, srv, "GET", "/api/release-templates", "")
	var got []ReleaseTemplate
	if code != 200 || json.Unmarshal([]byte(body), &got) != nil || len(got) != 1 ||
		got[0].Key != "gradual" || len(got[0].Milestones) != 3 || got[0].Milestones[1].AdvanceAfter != "24h" {
		t.Fatalf("list = %d %s", code, body)
	}
	if code, _ := do(t, srv, "DELETE", "/api/release-templates/gradual", ""); code != 200 {
		t.Fatal(code)
	}
	if code, _ := do(t, srv, "DELETE", "/api/release-templates/gradual", ""); code != 404 {
		t.Fatalf("second delete = %d", code)
	}
}

func TestTemplateValidation(t *testing.T) {
	_, srv := newTestApp(t)
	ok := `{"conditions":[],"value":true}`
	cases := map[string]struct{ path, body string }{
		"no milestones":  {"gradual", `{"name":"x","milestones":[]}`},
		"no name":        {"gradual", `{"name":"","milestones":[{"name":"a","rules":[` + ok + `]}]}`},
		"milestone name": {"gradual", `{"name":"x","milestones":[{"name":"","rules":[` + ok + `]}]}`},
		"no rules":       {"gradual", `{"name":"x","milestones":[{"name":"a","rules":[]}]}`},
		"bad duration":   {"gradual", `{"name":"x","milestones":[{"name":"a","rules":[` + ok + `],"advance_after":"soon"}]}`},
		"negative":       {"gradual", `{"name":"x","milestones":[{"name":"a","rules":[` + ok + `],"advance_after":"-1h"}]}`},
		"invalid rule":   {"gradual", `{"name":"x","milestones":[{"name":"a","rules":[{"conditions":[],"value":true,"rollout":{"percent":150}}]}]}`},
		"bad key":        {"Bad_Key", `{"name":"x","milestones":[{"name":"a","rules":[` + ok + `]}]}`},
	}
	for name, c := range cases {
		if code, body := do(t, srv, "PUT", "/api/release-templates/"+c.path, c.body); code != 400 {
			t.Errorf("%s: code = %d (%s), want 400", name, code, body)
		}
	}
}

func releaseSetup(t *testing.T) (*App, *httptest.Server) {
	t.Helper()
	app, srv := newTestApp(t)
	put(t, srv, "/api/release-templates/gradual", gradualTmpl)
	put(t, srv, "/api/flags/"+releaseFlag, `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/"+releaseFlag, `{"enabled":false,"default":false,"rules":[]}`)
	return app, srv
}

func relURL(env string) string {
	return "/api/environments/" + env + "/flags/" + releaseFlag + "/release"
}

func startPlan(t *testing.T, srv *httptest.Server, body string) ReleasePlan {
	t.Helper()
	code, out := do(t, srv, "POST", relURL("production"), body)
	var p ReleasePlan
	if code != 200 || json.Unmarshal([]byte(out), &p) != nil {
		t.Fatalf("start = %d %s", code, out)
	}
	return p
}

func act(t *testing.T, srv *httptest.Server, action string, want int) ReleasePlan {
	t.Helper()
	method, url := "POST", relURL("production")+"/"+action
	if action == "stop" {
		method, url = "DELETE", relURL("production")
	}
	code, out := do(t, srv, method, url, "")
	if code != want {
		t.Fatalf("%s = %d %s, want %d", action, code, out, want)
	}
	var p ReleasePlan
	_ = json.Unmarshal([]byte(out), &p)
	return p
}

func planNow(t *testing.T, app *App) releaseView {
	t.Helper()
	view, err := app.currentPlan(context.Background(), "production", releaseFlag)
	mustNil(t, err)
	return view
}

func pendingRefs(t *testing.T, app *App) []string {
	t.Helper()
	rows, err := app.db.Query(`SELECT ref FROM jobs WHERE kind='release.advance' AND state='pending' ORDER BY id`)
	mustNil(t, err)
	defer rows.Close()
	var refs []string
	for rows.Next() {
		var r string
		mustNil(t, rows.Scan(&r))
		refs = append(refs, r)
	}
	return refs
}

func fireAdvance(t *testing.T, app *App, ref string) {
	t.Helper()
	ctx := context.Background()
	mustNil(t, app.withTx(ctx, func(tx *sql.Tx) error {
		if err := app.releaseAdvanceJob(ctx, tx, ref); !errors.Is(err, store.ErrOutcomeStored) {
			return err
		}
		return nil
	}))
}

func livePercent(t *testing.T, app *App) float64 {
	t.Helper()
	f, _ := app.store.Get("production", releaseFlag)
	if len(f.Rules) == 0 {
		return -1
	}
	if f.Rules[0].Rollout == nil {
		return -2
	}
	return f.Rules[0].Rollout.Percent
}

func TestReleaseStartAppliesFirstMilestone(t *testing.T) {
	app, srv := releaseSetup(t)
	p := startPlan(t, srv, `{"template":"gradual"}`)
	f, _ := app.store.Get("production", releaseFlag)
	if p.State != "active" || p.Current != 0 || !f.Enabled || livePercent(t, app) != 1 {
		t.Fatalf("plan=%+v flag=%+v", p, f)
	}
	if refs := pendingRefs(t, app); len(refs) != 1 || refs[0] != fmt.Sprintf("%d:0", p.ID) {
		t.Fatalf("jobs = %v", refs)
	}
	if code, _ := do(t, srv, "POST", relURL("production"), `{"template":"nope"}`); code != 404 {
		t.Fatalf("unknown template = %d", code)
	}
}

func TestReleaseOnePerFlagEnv(t *testing.T) {
	_, srv := releaseSetup(t)
	startPlan(t, srv, `{"template":"gradual"}`)
	if code, _ := do(t, srv, "POST", relURL("production"), `{"template":"gradual"}`); code != 409 {
		t.Fatalf("second start = %d", code)
	}
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	if code, out := do(t, srv, "POST", relURL("staging"), `{"template":"gradual"}`); code != 200 {
		t.Fatalf("other env = %d %s", code, out)
	}
}

func TestReleaseAdvanceToCompletion(t *testing.T) {
	app, srv := releaseSetup(t)
	startPlan(t, srv, `{"template":"gradual"}`)
	if p := act(t, srv, "advance", 200); p.Current != 1 || p.State != "active" || livePercent(t, app) != 10 {
		t.Fatalf("%+v", p)
	}
	if p := act(t, srv, "advance", 200); p.Current != 2 || livePercent(t, app) != -2 {
		t.Fatalf("%+v", p)
	}
	if refs := pendingRefs(t, app); len(refs) != 0 {
		t.Fatalf("last milestone has no timer, jobs = %v", refs)
	}
	if p := act(t, srv, "advance", 200); p.State != "completed" || livePercent(t, app) != -2 {
		t.Fatalf("%+v", p)
	}
	act(t, srv, "advance", 409)
	startPlan(t, srv, `{"template":"gradual"}`)
}

func TestReleaseActionMatrix(t *testing.T) {
	want := map[string][]string{
		"active": {"advance", "pause", "rollback", "stop"}, "paused": {"resume", "rollback", "stop"},
		"awaiting_approval": {}, "completed": {}, "rolled_back": {},
	}
	for state, allowed := range want {
		for _, a := range []string{"advance", "pause", "resume", "rollback", "stop"} {
			if got, exp := releaseActionAllowed(state, a), slices.Contains(allowed, a); got != exp {
				t.Errorf("%s/%s = %v, want %v", state, a, got, exp)
			}
		}
	}
}

func TestReleasePauseCancelsTimerAndResumeRearms(t *testing.T) {
	app, srv := releaseSetup(t)
	p := startPlan(t, srv, `{"template":"gradual"}`)
	if got := act(t, srv, "pause", 200); got.State != "paused" {
		t.Fatalf("%+v", got)
	}
	if len(pendingRefs(t, app)) != 0 {
		t.Fatal("pause must cancel the timer")
	}
	fireAdvance(t, app, fmt.Sprintf("%d:0", p.ID))
	if cur := planNow(t, app); cur.Current != 0 || cur.State != "paused" {
		t.Fatalf("stale timer moved plan: %+v", cur)
	}
	act(t, srv, "pause", 409)
	act(t, srv, "advance", 409)
	if got := act(t, srv, "resume", 200); got.State != "active" {
		t.Fatalf("%+v", got)
	}
	if len(pendingRefs(t, app)) != 1 {
		t.Fatal("resume must re-arm the timer")
	}
	act(t, srv, "resume", 409)
}

func TestReleaseTimerAdvancesAndStaleRefIgnored(t *testing.T) {
	app, srv := releaseSetup(t)
	p := startPlan(t, srv, `{"template":"gradual"}`)
	mustNil(t, app.withTx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE jobs SET state='done' WHERE kind='release.advance'`)
		return err
	}))
	fireAdvance(t, app, fmt.Sprintf("%d:0", p.ID))
	if cur := planNow(t, app); cur.Current != 1 || livePercent(t, app) != 10 {
		t.Fatalf("%+v", cur)
	}
	if refs := pendingRefs(t, app); len(refs) != 1 || refs[0] != fmt.Sprintf("%d:1", p.ID) {
		t.Fatalf("jobs = %v", refs)
	}
	fireAdvance(t, app, fmt.Sprintf("%d:0", p.ID))
	if cur := planNow(t, app); cur.Current != 1 {
		t.Fatalf("stale ref advanced: %+v", cur)
	}
}

func TestReleaseManualAdvanceCancelsOldTimer(t *testing.T) {
	app, srv := releaseSetup(t)
	p := startPlan(t, srv, `{"template":"gradual"}`)
	act(t, srv, "advance", 200)
	if refs := pendingRefs(t, app); len(refs) != 1 || refs[0] != fmt.Sprintf("%d:1", p.ID) {
		t.Fatalf("jobs = %v", refs)
	}
}

func TestReleaseRollback(t *testing.T) {
	app, srv := releaseSetup(t)
	startPlan(t, srv, `{"template":"gradual"}`)
	act(t, srv, "advance", 200)
	if p := act(t, srv, "rollback", 200); p.State != "rolled_back" || p.Current != 0 || livePercent(t, app) != 1 {
		t.Fatalf("%+v", p)
	}
	if len(pendingRefs(t, app)) != 0 {
		t.Fatal("rollback must cancel the timer")
	}
	act(t, srv, "rollback", 409)
	put(t, srv, "/api/environments/production/flags/"+releaseFlag, `{"enabled":false,"default":false,"rules":[]}`)
	startPlan(t, srv, `{"template":"gradual"}`)
	if p := act(t, srv, "rollback", 200); p.State != "rolled_back" {
		t.Fatalf("%+v", p)
	}
	f, _ := app.store.Get("production", releaseFlag)
	if f.Enabled || len(f.Rules) != 0 {
		t.Fatalf("base not restored: %+v", f)
	}
}

func TestReleaseSnapshotSurvivesTemplateChange(t *testing.T) {
	app, srv := releaseSetup(t)
	startPlan(t, srv, `{"template":"gradual"}`)
	put(t, srv, "/api/release-templates/gradual", `{"name":"x","milestones":[{"name":"all","rules":[{"conditions":[],"value":true}]}]}`)
	do(t, srv, "DELETE", "/api/release-templates/gradual", "")
	act(t, srv, "advance", 200)
	if livePercent(t, app) != 10 {
		t.Fatalf("plan followed the edited template: %v", livePercent(t, app))
	}
	code, body := do(t, srv, "GET", relURL("production"), "")
	var v releaseView
	if code != 200 || json.Unmarshal([]byte(body), &v) != nil || len(v.Milestones) != 3 {
		t.Fatalf("GET = %d %s", code, body)
	}
}

func TestReleaseGetAndUnknownAction(t *testing.T) {
	_, srv := releaseSetup(t)
	if code, _ := do(t, srv, "GET", relURL("production"), ""); code != 404 {
		t.Fatalf("no plan = %d", code)
	}
	startPlan(t, srv, `{"template":"gradual"}`)
	for _, path := range []string{"/explode", "/stop"} {
		if code, _ := do(t, srv, "POST", relURL("production")+path, ""); code != 404 {
			t.Fatalf("unknown action %s = %d", path, code)
		}
	}
	if code, _ := do(t, srv, "POST", "/api/environments/production/flags/ghost/release", `{"template":"gradual"}`); code != 404 {
		t.Fatalf("unknown flag = %d", code)
	}
}

func TestReleaseRecordsEvents(t *testing.T) {
	app, srv := releaseSetup(t)
	startPlan(t, srv, `{"template":"gradual"}`)
	act(t, srv, "advance", 200)
	act(t, srv, "pause", 200)
	act(t, srv, "resume", 200)
	act(t, srv, "rollback", 200)
	evs, err := app.store.Events(store.EventQuery{Limit: 100})
	mustNil(t, err)
	seen := map[string]bool{}
	for _, e := range evs {
		if e.Flag == releaseFlag {
			seen[e.Type] = true
		}
	}
	for _, ty := range []string{"release.started", "release.advanced", "release.paused", "release.resumed", "release.rolled_back"} {
		if !seen[ty] {
			t.Errorf("missing event %s (have %v)", ty, seen)
		}
	}
}

func TestReleaseKeepsChangesMadeOutside(t *testing.T) {
	app, srv := releaseSetup(t)
	tok := signalEndpoint(t, srv, "alerts")
	p := startPlan(t, srv, fmt.Sprintf(`{"template":"gradual","safeguards":`+firing+`}`, true))
	killed := `{"enabled":false,"default":false,"rules":[]}`
	put(t, srv, "/api/environments/production/flags/"+releaseFlag, killed)
	for _, a := range []string{"advance", "rollback"} {
		act(t, srv, a, 409)
	}
	fireAdvance(t, app, fmt.Sprintf("%d:0", p.ID))
	if cur := planNow(t, app); cur.State != "paused" || !strings.Contains(cur.Reason, "changed outside") {
		t.Fatalf("%+v", cur)
	}
	act(t, srv, "resume", 409)
	sendSignal(t, srv, tok, "alerts", `{"status":"firing"}`)
	if cur := planNow(t, app); cur.State != "paused" || !strings.Contains(cur.Reason, "rollback refused") {
		t.Fatalf("%+v", cur)
	}
	if f, _ := app.store.Get("production", releaseFlag); f.Enabled {
		t.Fatalf("kill switch overwritten: %+v", f)
	}
	if got := act(t, srv, "stop", 200); got.State != "rolled_back" {
		t.Fatalf("%+v", got)
	}
	if f, _ := app.store.Get("production", releaseFlag); f.Enabled {
		t.Fatalf("stop wrote state: %+v", f)
	}
}

func TestReleaseStopsWhenSegmentChanges(t *testing.T) {
	app, srv := releaseSetup(t)
	segment := func(value string) {
		put(t, srv, "/api/segments/beta", `{"name":"Beta","conditions":[{"attr":"plan","op":"eq","value":"`+value+`"}]}`)
	}
	segment("beta")
	put(t, srv, "/api/release-templates/seg", `{"name":"s","milestones":[
		{"name":"one","rules":[{"conditions":[],"value":true,"rollout":{"percent":1}}]},
		{"name":"beta","rules":[{"conditions":[],"segments":["beta"],"value":true}]}]}`)
	startPlan(t, srv, `{"template":"seg"}`)
	segment("everyone")
	act(t, srv, "advance", 409)
	if livePercent(t, app) != 1 {
		t.Fatal("advanced with a changed segment")
	}
	act(t, srv, "rollback", 200)
	put(t, srv, "/api/release-templates/ghost", `{"name":"s","milestones":[{"name":"g","rules":[{"conditions":[],"segments":["ghost"],"value":true}]}]}`)
	if code, out := do(t, srv, "POST", relURL("production"), `{"template":"ghost"}`); code != 400 {
		t.Fatalf("unknown segment = %d %s", code, out)
	}
}

func jobsInState(t *testing.T, app *App, state string) int {
	t.Helper()
	var n int
	mustNil(t, app.db.QueryRow(`SELECT count(*) FROM jobs WHERE state=?`, state).Scan(&n))
	return n
}

func TestReleaseEndsWhenItsTargetGoesAway(t *testing.T) {
	cases := map[string]func(t *testing.T, srv *httptest.Server){
		"flag deleted and recreated": func(t *testing.T, srv *httptest.Server) {
			if code, out := do(t, srv, "DELETE", "/api/flags/"+releaseFlag, ""); code != 200 {
				t.Fatal(code, out)
			}
			put(t, srv, "/api/flags/"+releaseFlag, `{"description":"new"}`)
		},
		"flag moved": func(t *testing.T, srv *httptest.Server) {
			put(t, srv, "/api/projects/other", `{"name":"Other"}`)
			put(t, srv, "/api/flags/"+releaseFlag, `{"description":"x","project":"other"}`)
			put(t, srv, "/api/flags/"+releaseFlag, `{"description":"x","project":"default"}`)
		},
		"environment deleted and recreated": func(t *testing.T, srv *httptest.Server) {
			put(t, srv, "/api/environments/spare", `{"name":"Spare"}`)
			if code, out := do(t, srv, "DELETE", "/api/environments/production", ""); code != 200 {
				t.Fatal(code, out)
			}
			put(t, srv, "/api/environments/production", `{"name":"production"}`)
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			app, srv := releaseSetup(t)
			p := startPlan(t, srv, `{"template":"gradual"}`)
			change(t, srv)
			var state string
			mustNil(t, app.db.QueryRow(`SELECT state FROM release_plans WHERE id=?`, p.ID).Scan(&state))
			if state != "rolled_back" || len(pendingRefs(t, app)) != 0 {
				t.Fatalf("state=%s jobs=%v", state, pendingRefs(t, app))
			}
			before, _ := app.store.StateOf("production", releaseFlag)
			fireAdvance(t, app, fmt.Sprintf("%d:0", p.ID))
			after, _ := app.store.StateOf("production", releaseFlag)
			if !sameState(before, after) {
				t.Fatalf("late timer wrote: %+v -> %+v", before, after)
			}
			startPlan(t, srv, `{"template":"gradual"}`)
		})
	}
}

func TestReleasePermissions(t *testing.T) {
	app, srv := releaseSetup(t)
	viewer, _ := newUser(t, app, "viewer@example.com", "viewer")
	stagingOnly, userID := newUser(t, app, "staging@example.com", "viewer")
	put(t, srv, "/api/roles/stage", `{"name":"Stage","type":"project","grants":[{"perm":"state.write","envs":["staging"]}]}`)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/projects/default/access", fmt.Sprintf(`[{"principal_type":"user","principal_id":"%d","role":"stage"}]`, userID))
	editor, _ := newUser(t, app, "editor@example.com", "editor")
	for _, token := range []string{viewer, editor} {
		if code, out := doUser(t, srv, token, "PUT", "/api/release-templates/x", gradualTmpl); code != 403 {
			t.Fatalf("template write = %d %s", code, out)
		}
	}
	if code, _ := doUser(t, srv, viewer, "POST", relURL("production"), `{"template":"gradual"}`); code != 403 {
		t.Fatalf("viewer start = %d", code)
	}
	if code, _ := doUser(t, srv, stagingOnly, "POST", relURL("production"), `{"template":"gradual"}`); code != 403 {
		t.Fatalf("staging writer in production = %d", code)
	}
	if code, out := doUser(t, srv, stagingOnly, "POST", relURL("staging"), `{"template":"gradual"}`); code != 200 {
		t.Fatalf("staging writer in staging = %d %s", code, out)
	}
	startPlan(t, srv, `{"template":"gradual"}`)
	for _, action := range []string{"advance", "pause", "resume", "rollback"} {
		if code, _ := doUser(t, srv, viewer, "POST", relURL("production")+"/"+action, ""); code != 403 {
			t.Fatalf("viewer %s = %d", action, code)
		}
	}
	if code, _ := doUser(t, srv, viewer, "DELETE", relURL("production"), ""); code != 403 {
		t.Fatalf("viewer stop = %d", code)
	}
	if code, _ := doUser(t, srv, viewer, "GET", relURL("production"), ""); code != 200 {
		t.Fatal("viewer must read an open project")
	}
	server := mkKey(t, srv, fmt.Sprintf(`{"name":"s","type":%q,"env":"production","projects":["*"]}`, auth.KeyServer))
	if code, _ := doAs(t, srv, server, "GET", relURL("production"), ""); code != 403 {
		t.Fatalf("server key = %d", code)
	}
	put(t, srv, "/api/projects/secret", `{"name":"Secret","visibility":"private"}`)
	put(t, srv, "/api/flags/hidden", `{"description":"x","project":"secret"}`)
	if code, _ := do(t, srv, "POST", "/api/environments/production/flags/hidden/release", `{"template":"gradual"}`); code != 200 {
		t.Fatal(code)
	}
	for _, method := range []string{"GET", "POST", "DELETE"} {
		if code, _ := doUser(t, srv, viewer, method, "/api/environments/production/flags/hidden/release", ""); code != 404 {
			t.Fatalf("private %s = %d", method, code)
		}
	}
}

func signalEndpoint(t *testing.T, srv *httptest.Server, key string) string {
	t.Helper()
	code, body := do(t, srv, "PUT", "/api/signal-endpoints/"+key, `{"name":"`+key+`"}`)
	var out struct {
		Token string `json:"token"`
	}
	if code != 200 || json.Unmarshal([]byte(body), &out) != nil || out.Token == "" {
		t.Fatalf("endpoint = %d %s", code, body)
	}
	return out.Token
}

func sendSignal(t *testing.T, srv *httptest.Server, token, endpoint, body string) {
	t.Helper()
	if code, out := doAs(t, srv, token, "POST", "/api/signals/"+endpoint, body); code != 202 {
		t.Fatalf("signal = %d %s", code, out)
	}
}

const firing = `[{"endpoint":"alerts","filters":[{"attr":"status","op":"eq","value":"firing"}],"rollback":%v}]`

func TestSafeguardPausesOnMatchingSignal(t *testing.T) {
	app, srv := releaseSetup(t)
	tok := signalEndpoint(t, srv, "alerts")
	startPlan(t, srv, fmt.Sprintf(`{"template":"gradual","safeguards":`+firing+`}`, false))
	sendSignal(t, srv, tok, "alerts", `{"status":"firing"}`)
	cur := planNow(t, app)
	if cur.State != "paused" || cur.Current != 0 || livePercent(t, app) != 1 {
		t.Fatalf("%+v", cur)
	}
	if len(pendingRefs(t, app)) != 0 {
		t.Fatal("timer must be cancelled")
	}
	sendSignal(t, srv, tok, "alerts", `{"status":"firing"}`)
	if cur = planNow(t, app); cur.State != "paused" {
		t.Fatalf("%+v", cur)
	}
	if code, out := do(t, srv, "DELETE", "/api/signal-endpoints/alerts", ""); code != 409 {
		t.Fatalf("delete used endpoint = %d %s", code, out)
	}
	act(t, srv, "rollback", 200)
	if code, out := do(t, srv, "DELETE", "/api/signal-endpoints/alerts", ""); code != 200 {
		t.Fatalf("delete unused endpoint = %d %s", code, out)
	}
}

func TestSafeguardIgnoresNonMatching(t *testing.T) {
	app, srv := releaseSetup(t)
	tok, other := signalEndpoint(t, srv, "alerts"), signalEndpoint(t, srv, "other")
	startPlan(t, srv, fmt.Sprintf(`{"template":"gradual","safeguards":`+firing+`}`, false))
	sendSignal(t, srv, tok, "alerts", `{"status":"resolved"}`)
	sendSignal(t, srv, other, "other", `{"status":"firing"}`)
	sendSignal(t, srv, tok, "alerts", `{}`)
	if cur := planNow(t, app); cur.State != "active" {
		t.Fatalf("%+v", cur)
	}
}

func TestSafeguardRollsBackToPreviousMilestone(t *testing.T) {
	app, srv := releaseSetup(t)
	tok := signalEndpoint(t, srv, "alerts")
	startPlan(t, srv, fmt.Sprintf(`{"template":"gradual","safeguards":`+firing+`}`, true))
	act(t, srv, "advance", 200)
	sendSignal(t, srv, tok, "alerts", `{"status":"firing"}`)
	cur := planNow(t, app)
	if cur.State != "rolled_back" || cur.Current != 0 || livePercent(t, app) != 1 {
		t.Fatalf("%+v", cur)
	}
	var actor string
	mustNil(t, app.db.QueryRow(`SELECT actor_type FROM events WHERE type='release.rolled_back'`).Scan(&actor))
	if actor != "safeguard" {
		t.Fatalf("actor = %s", actor)
	}
}

func TestSafeguardNestedPayloadAndFinishedPlan(t *testing.T) {
	app, srv := releaseSetup(t)
	tok := signalEndpoint(t, srv, "alerts")
	startPlan(t, srv, `{"template":"gradual","safeguards":[{"endpoint":"alerts","filters":[{"attr":"alerts.0.labels.severity","op":"eq","value":"critical"}],"rollback":false}]}`)
	sendSignal(t, srv, tok, "alerts", `{"alerts":[{"labels":{"severity":"critical"}}]}`)
	if cur := planNow(t, app); cur.State != "paused" {
		t.Fatalf("%+v", cur)
	}
	act(t, srv, "rollback", 200)
	sendSignal(t, srv, tok, "alerts", `{"alerts":[{"labels":{"severity":"critical"}}]}`)
	if cur := planNow(t, app); cur.State != "rolled_back" {
		t.Fatalf("finished plan changed: %+v", cur)
	}
}

func TestSafeguardValidation(t *testing.T) {
	_, srv := releaseSetup(t)
	signalEndpoint(t, srv, "alerts")
	for _, safeguard := range []string{
		`{"endpoint":""}`,
		`{"endpoint":"nope"}`,
		`{"endpoint":"alerts","filters":[{"attr":"a","op":"matches","value":1}]}`,
	} {
		if code, out := do(t, srv, "POST", relURL("production"), `{"template":"gradual","safeguards":[`+safeguard+`]}`); code != 400 {
			t.Fatalf("%s = %d %s", safeguard, code, out)
		}
	}
}

func releaseCRSetup(t *testing.T) (*App, *httptest.Server, ReleasePlan) {
	t.Helper()
	app, srv := releaseSetup(t)
	protect(t, srv, "default", "production", 1)
	return app, srv, startPlan(t, srv, `{"template":"gradual"}`)
}

func approveAndApply(t *testing.T, app *App, srv *httptest.Server, id int64) {
	t.Helper()
	approver, _ := newUser(t, app, fmt.Sprintf("approver%d@example.com", id), "admin")
	if code, out := crAct(t, srv, approver, id, "approve", ""); code != 200 {
		t.Fatalf("approve = %d %s", code, out)
	}
	if code, out := do(t, srv, "POST", "/api/change-requests/"+itoa(id)+"/apply", ""); code != 200 {
		t.Fatalf("apply = %d %s", code, out)
	}
}

func TestReleaseStartInProtectedEnvOpensCR(t *testing.T) {
	app, srv, p := releaseCRSetup(t)
	if p.State != "awaiting_approval" || p.PendingCR == nil || p.Current != 0 {
		t.Fatalf("%+v", p)
	}
	if f, _ := app.store.Get("production", releaseFlag); f.Enabled || len(f.Rules) != 0 {
		t.Fatalf("state written before approval: %+v", f)
	}
	if len(pendingRefs(t, app)) != 0 {
		t.Fatal("no timer before approval")
	}
	cr := createGet(t, srv, *p.PendingCR)
	if cr.State != "in_review" || len(cr.Changes) != 1 || cr.Changes[0].Op != "set_state" || cr.Changes[0].Flag != releaseFlag ||
		cr.Changes[0].Payload == nil || len(cr.Changes[0].Payload.Rules) != 1 || cr.Env != "production" {
		t.Fatalf("%+v", cr)
	}
	for _, a := range []string{"advance", "pause", "resume", "rollback", "stop"} {
		act(t, srv, a, 409)
	}
}

func TestReleaseCRAppliedGoesActiveAndRollbackBypasses(t *testing.T) {
	app, srv, p := releaseCRSetup(t)
	approveAndApply(t, app, srv, *p.PendingCR)
	cur := planNow(t, app)
	if cur.State != "active" || cur.PendingCR != nil || cur.Current != 0 || livePercent(t, app) != 1 {
		t.Fatalf("%+v", cur)
	}
	if refs := pendingRefs(t, app); len(refs) != 1 || refs[0] != fmt.Sprintf("%d:0", p.ID) {
		t.Fatalf("jobs = %v", refs)
	}
	next := act(t, srv, "advance", 200)
	if next.State != "awaiting_approval" || livePercent(t, app) != 1 {
		t.Fatalf("manual advance must not write: %+v", next)
	}
	if code, out := do(t, srv, "POST", "/api/change-requests/"+itoa(*next.PendingCR)+"/cancel", ""); code != 200 {
		t.Fatal(code, out)
	}
	if got := act(t, srv, "rollback", 200); got.State != "rolled_back" || got.PendingCR != nil {
		t.Fatalf("%+v", got)
	}
	if f, _ := app.store.Get("production", releaseFlag); f.Enabled || len(f.Rules) != 0 {
		t.Fatalf("base not restored: %+v", f)
	}
}

func TestReleaseStartCRRejectedRollsBack(t *testing.T) {
	app, srv, p := releaseCRSetup(t)
	if code, out := do(t, srv, "POST", "/api/change-requests/"+itoa(*p.PendingCR)+"/reject", ""); code != 200 {
		t.Fatal(code, out)
	}
	cur := planNow(t, app)
	if cur.State != "rolled_back" || cur.PendingCR != nil || livePercent(t, app) != -1 {
		t.Fatalf("%+v", cur)
	}
	startPlan(t, srv, `{"template":"gradual"}`)
}

func TestReleaseAdvanceCRCancelledPauses(t *testing.T) {
	app, srv, p := releaseCRSetup(t)
	approveAndApply(t, app, srv, *p.PendingCR)
	fireAdvance(t, app, fmt.Sprintf("%d:0", p.ID))
	cur := planNow(t, app)
	if cur.State != "awaiting_approval" || cur.Current != 1 || cur.PendingCR == nil || livePercent(t, app) != 1 {
		t.Fatalf("%+v", cur)
	}
	if code, out := do(t, srv, "POST", "/api/change-requests/"+itoa(*cur.PendingCR)+"/cancel", ""); code != 200 {
		t.Fatal(code, out)
	}
	cur = planNow(t, app)
	if cur.State != "paused" || cur.Current != 0 || cur.PendingCR != nil || livePercent(t, app) != 1 {
		t.Fatalf("%+v", cur)
	}
	act(t, srv, "resume", 200)
}

func TestReleaseStarterCannotApproveTimerChangeRequest(t *testing.T) {
	app, srv := releaseSetup(t)
	protect(t, srv, "default", "production", 1)
	starter, starterID := newUser(t, app, "starter@example.com", "admin")
	if code, out := doUser(t, srv, starter, "POST", relURL("production"), `{"template":"gradual"}`); code != 200 {
		t.Fatal(code, out)
	}
	first := planNow(t, app)
	approveAndApply(t, app, srv, *first.PendingCR)
	fireAdvance(t, app, fmt.Sprintf("%d:0", first.ID))
	cr := createGet(t, srv, *planNow(t, app).PendingCR)
	if cr.AuthorID != starterID {
		t.Fatalf("author = %d, want %d", cr.AuthorID, starterID)
	}
	if code, _ := crAct(t, srv, starter, cr.ID, "approve", ""); code != 403 {
		t.Fatalf("starter approved own milestone: %d", code)
	}
}

func TestReleaseEditedChangeRequestPauses(t *testing.T) {
	app, srv, p := releaseCRSetup(t)
	edit := `{"title":"wider","changes":[{"op":"set_state","flag":"new-checkout","payload":{"enabled":true,"default":true,"rules":[]}}]}`
	if code, out := do(t, srv, "PUT", "/api/change-requests/"+itoa(*p.PendingCR), edit); code != 200 {
		t.Fatal(code, out)
	}
	approveAndApply(t, app, srv, *p.PendingCR)
	cur := planNow(t, app)
	if cur.State != "paused" || !strings.Contains(cur.Reason, "edited") || len(pendingRefs(t, app)) != 0 {
		t.Fatalf("%+v", cur)
	}
	act(t, srv, "advance", 409)
	act(t, srv, "rollback", 409)
	act(t, srv, "stop", 200)
}

func TestSafeguardWhileAwaitingPausesOnApply(t *testing.T) {
	app, srv := releaseSetup(t)
	protect(t, srv, "default", "production", 1)
	tok := signalEndpoint(t, srv, "alerts")
	p := startPlan(t, srv, fmt.Sprintf(`{"template":"gradual","safeguards":`+firing+`}`, true))
	sendSignal(t, srv, tok, "alerts", `{"status":"firing"}`)
	if cur := planNow(t, app); cur.State != "awaiting_approval" || cur.Reason == "" {
		t.Fatalf("%+v", cur)
	}
	approveAndApply(t, app, srv, *p.PendingCR)
	cur := planNow(t, app)
	if cur.State != "paused" || livePercent(t, app) != 1 || len(pendingRefs(t, app)) != 0 {
		t.Fatalf("%+v", cur)
	}
}

func TestReleaseDeletedFlagCancelsItsChangeRequest(t *testing.T) {
	app, srv, p := releaseCRSetup(t)
	if code, out := do(t, srv, "DELETE", "/api/flags/"+releaseFlag, ""); code != 200 {
		t.Fatal(code, out)
	}
	if cr := createGet(t, srv, *p.PendingCR); cr.State != "cancelled" {
		t.Fatalf("change request = %s", cr.State)
	}
	var state string
	mustNil(t, app.db.QueryRow(`SELECT state FROM release_plans WHERE id=?`, p.ID).Scan(&state))
	if state != "rolled_back" {
		t.Fatal(state)
	}
}

func TestReleaseSchedulerRunsTimers(t *testing.T) {
	quick := `{"name":"q","milestones":[
		{"name":"a","rules":[{"conditions":[],"value":true,"rollout":{"percent":1}}],"advance_after":"20ms"},
		{"name":"b","rules":[{"conditions":[],"value":true,"rollout":{"percent":10}}]}]}`
	app, srv := releaseSetup(t)
	put(t, srv, "/api/release-templates/quick", quick)
	startPlan(t, srv, `{"template":"quick"}`)
	waitForCR(t, 5*time.Second, func() bool { return planNow(t, app).Current == 1 && livePercent(t, app) == 10 })
	if jobsInState(t, app, "failed") != 0 {
		t.Fatal("a scheduler job failed")
	}
	act(t, srv, "rollback", 200)
	protect(t, srv, "default", "production", 1)
	p := startPlan(t, srv, `{"template":"quick"}`)
	approveAndApply(t, app, srv, *p.PendingCR)
	waitForCR(t, 5*time.Second, func() bool { return planNow(t, app).Current == 1 })
	if cur := planNow(t, app); cur.State != "awaiting_approval" || livePercent(t, app) != 1 || jobsInState(t, app, "failed") != 0 {
		t.Fatalf("%+v", cur)
	}
}

func TestRollbackCannotPublishEditedSegment(t *testing.T) {
	app, srv := releaseSetup(t)
	segment := func(value string) {
		put(t, srv, "/api/segments/beta", `{"name":"Beta","conditions":[{"attr":"plan","op":"eq","value":"`+value+`"}]}`)
	}
	segment("beta")
	put(t, srv, "/api/release-templates/targeted", `{"name":"Targeted","milestones":[
		{"name":"beta","rules":[{"conditions":[],"segments":["beta"],"value":true}]},
		{"name":"10%","rules":[{"conditions":[],"value":true,"rollout":{"percent":10}}]}]}`)
	protect(t, srv, "default", "production", 1)
	p := startPlan(t, srv, `{"template":"targeted"}`)
	approveAndApply(t, app, srv, *p.PendingCR)
	next := act(t, srv, "advance", 200)
	approveAndApply(t, app, srv, *next.PendingCR)
	segment("everyone")
	act(t, srv, "rollback", 409)
	if livePercent(t, app) != 10 {
		t.Fatal("refused rollback changed the flag")
	}
	segment("beta")
	act(t, srv, "rollback", 200)
}

func TestDeletedProjectTakesItsReleasePlans(t *testing.T) {
	_, srv := releaseSetup(t)
	put(t, srv, "/api/projects/p", `{"name":"P"}`)
	put(t, srv, "/api/flags/pf", `{"description":"x","project":"p"}`)
	path := "/api/environments/production/flags/pf/release"
	if code, out := do(t, srv, "POST", path, `{"template":"gradual"}`); code != 200 {
		t.Fatalf("start = %d %s", code, out)
	}
	do(t, srv, "DELETE", "/api/flags/pf", "")
	if code, out := do(t, srv, "DELETE", "/api/projects/p", ""); code/100 != 2 {
		t.Fatalf("delete project = %d %s", code, out)
	}
	put(t, srv, "/api/projects/p", `{"name":"P again"}`)
	put(t, srv, "/api/flags/pf", `{"description":"x","project":"p"}`)
	if code, out := do(t, srv, "GET", path, ""); code != 404 {
		t.Fatalf("old plan in the new project = %d %s", code, out)
	}
}
