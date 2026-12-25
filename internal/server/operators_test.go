package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/store"
)

func TestConditionOperatorsValidateOverHTTP(t *testing.T) {
	app, srv := newTestApp(t)
	put(t, srv, "/api/environments/production", `{"name":"Production"}`)
	put(t, srv, "/api/flags/f", `{"description":"operators"}`)

	flagState := func(conditions string) string {
		return `{"enabled":true,"default":false,"rules":[{"conditions":[` + conditions + `],"value":true}]}`
	}
	cond := func(op string, value string) string {
		return fmt.Sprintf(`{"attr":"app","op":%q,"value":%s}`, op, value)
	}
	const url = "/api/environments/production/flags/f"

	flagCases := []struct {
		name string
		body string
		code int
	}{
		{"flag semver ok", flagState(cond("semver_gte", `"1.10"`)), 200},
		{"flag regex ok", flagState(cond("regex", `"^checkout-[0-9]+$"`)), 200},
		{"flag bad version", flagState(cond("semver_gt", `"1.01.0"`)), 400},
		{"flag version number", flagState(cond("semver_gt", `1.5`)), 400},
		{"flag bad regex", flagState(cond("regex", `"("`)), 400},
		{"flag long regex", flagState(cond("regex", `"`+strings.Repeat("a", 257)+`"`)), 400},
		{"flag contains ok", flagState(cond("contains", `"x"`)), 200},
		{"flag in ok", flagState(cond("in", `["x"]`)), 200},
		{"flag in empty list", flagState(cond("in", `[]`)), 200},
		{"flag gt ok", flagState(cond("gt", `1`)), 200},
		{"flag eq null", flagState(cond("eq", `null`)), 200},
		{"flag unknown operator", flagState(cond("startswith", `"x"`)), 400},
		{"flag in string", flagState(cond("in", `"x"`)), 400},
		{"flag contains number", flagState(cond("contains", `1`)), 400},
		{"flag gt string", flagState(cond("gt", `"1"`)), 400},
		{"flag lt null", flagState(cond("lt", `null`)), 400},
		{"flag no attribute", flagState(`{"attr":"","op":"eq","value":1}`), 400},
	}
	for _, c := range flagCases {
		code, body := do(t, srv, "PUT", url, c.body)
		if code != c.code {
			t.Errorf("%s: status %d, want %d: %s", c.name, code, c.code, body)
		}
	}

	segmentCases := []struct {
		name string
		body string
		code int
	}{
		{"segment regex ok", `{"name":"S","conditions":[{"attr":"app","op":"regex","value":"^pro"}]}`, 200},
		{"segment bad version", `{"name":"S2","conditions":[{"attr":"app","op":"semver_lt","value":"1.-1"}]}`, 400},
		{"segment bad regex", `{"name":"S3","conditions":[{"attr":"app","op":"regex","value":"a{1001}"}]}`, 400},
		{"segment in string", `{"name":"S4","conditions":[{"attr":"app","op":"in","value":"a"}]}`, 400},
		{"segment unknown operator", `{"name":"S4","conditions":[{"attr":"app","op":"startswith","value":"a"}]}`, 400},
	}
	for i, c := range segmentCases {
		code, body := do(t, srv, "PUT", fmt.Sprintf("/api/segments/seg%d", i), c.body)
		if code != c.code {
			t.Errorf("%s: status %d, want %d: %s", c.name, code, c.code, body)
		}
	}

	mkEndpoint(t, srv, "alertmanager")
	sa := seedKillSwitch(t, app, srv, "admin")
	filterBody := func(filters string) string {
		return fmt.Sprintf(`{"name":"Kill checkout","endpoint":"alertmanager","enabled":true,"cooldown_seconds":0,"service_account_id":%d,
	 "filters":[%s],
	 "actions":[{"type":"disable_flag","project":"default","env":"production","flag":"kill-switch"}]}`, sa, filters)
	}
	filterCases := []struct {
		name string
		body string
		code int
	}{
		{"filter regex ok", filterBody(`{"attr":"status","op":"regex","value":"^fir"}`), 200},
		{"filter bad regex", filterBody(`{"attr":"status","op":"regex","value":"["}`), 400},
		{"filter bad version", filterBody(`{"attr":"commonLabels.version","op":"semver_gte","value":"v1..2"}`), 400},
		{"filter gt string", filterBody(`{"attr":"status","op":"gt","value":"1"}`), 400},
		{"filter unknown operator", filterBody(`{"attr":"status","op":"startswith","value":"f"}`), 400},
		{"filter old operator ok", filterBody(`{"attr":"status","op":"eq","value":"firing"}`), 200},
	}
	for _, c := range filterCases {
		code, body := do(t, srv, "PUT", "/api/action-sets/kill-checkout", c.body)
		if code != c.code {
			t.Errorf("%s: status %d, want %d: %s", c.name, code, c.code, body)
		}
	}
}

const misspelledRule = `{"conditions":[{"attr":"plan","op":"equals","value":"pro"}],"value":false}`

func storeMisspelledRule(t *testing.T, a *App, env, flag string) {
	t.Helper()
	var rule eval.Rule
	mustNil(t, json.Unmarshal([]byte(misspelledRule), &rule))
	mustNil(t, a.store.PutState(context.Background(), env, flag, store.State{Enabled: true, Default: json.RawMessage(`true`), Rules: []eval.Rule{rule}}))
}

func TestStoredConditionThatNeverMatchesCanStay(t *testing.T) {
	app, srv := newTestApp(t)
	const url = "/api/environments/production/flags/kill-switch"
	seedKillSwitch(t, app, srv, "admin")
	storeMisspelledRule(t, app, "production", "kill-switch")

	good := `{"conditions":[{"attr":"plan","op":"eq","value":"free"}],"value":false}`
	put(t, srv, url, `{"enabled":false,"default":true,"rules":[`+good+`,`+misspelledRule+`]}`)

	second := `{"conditions":[{"attr":"region","op":"equals","value":"eu"}],"value":false}`
	code, body := do(t, srv, "PUT", url, `{"enabled":true,"default":true,"rules":[`+misspelledRule+`,`+second+`]}`)
	if code != 400 || !strings.Contains(body, "rule 2") || !strings.Contains(body, "region") {
		t.Fatalf("second bad condition: %d %s", code, body)
	}
	if killSwitchOn(t, app) {
		t.Fatal("the refused write changed the flag")
	}
}

func TestSignalDisablesFlagWithConditionThatNeverMatches(t *testing.T) {
	app, srv := newTestApp(t)
	token := mkEndpoint(t, srv, "alertmanager")
	account := seedKillSwitch(t, app, srv, "admin")
	storeMisspelledRule(t, app, "production", "kill-switch")
	put(t, srv, "/api/action-sets/kill-checkout", actionSetBody(account, 0))
	if code, body := doAs(t, srv, token, "POST", "/api/signals/alertmanager", alertJSON(t)); code != 202 {
		t.Fatalf("%d %s", code, body)
	}
	if killSwitchOn(t, app) {
		t.Fatal("the signal did not disable the flag")
	}
}

func TestChangeRequestRefusesConditionThatNeverMatches(t *testing.T) {
	app, srv := newTestApp(t)
	seedKillSwitch(t, app, srv, "admin")
	protect(t, srv, "default", "production", 1)
	request := func(rules string) string {
		return `{"project":"default","env":"production","title":"T","changes":[{"flag":"kill-switch","op":"set_state","payload":{"enabled":true,"default":true,"rules":[` + rules + `]}}]}`
	}
	code, body := do(t, srv, "POST", "/api/change-requests", request(misspelledRule))
	if code != 400 || !strings.Contains(body, "kill-switch") {
		t.Fatalf("create: %d %s", code, body)
	}
	if _, list := do(t, srv, "GET", "/api/change-requests", ""); strings.Contains(list, `"title":"T"`) {
		t.Fatalf("refused request was stored: %s", list)
	}
	code, body = do(t, srv, "POST", "/api/change-requests", request(""))
	if code != 200 {
		t.Fatalf("create: %d %s", code, body)
	}
	var created ChangeRequest
	mustNil(t, json.Unmarshal([]byte(body), &created))
	edit := fmt.Sprintf("/api/change-requests/%d", created.ID)
	if code, body = do(t, srv, "PUT", edit, request(misspelledRule)); code != 400 {
		t.Fatalf("edit: %d %s", code, body)
	}
	_, err := app.db.Exec(`UPDATE change_requests SET changes=replace(changes,'"rules":[]',?)`, `"rules":[`+misspelledRule+`]`)
	mustNil(t, err)
	put(t, srv, edit, strings.Replace(request(misspelledRule), `"title":"T"`, `"title":"Renamed"`, 1))
}

func TestReleaseTemplateRefusesConditionThatNeverMatches(t *testing.T) {
	_, srv := newTestApp(t)
	code, body := do(t, srv, "PUT", "/api/release-templates/slow", `{"name":"Slow","milestones":[{"name":"First","rules":[`+misspelledRule+`]}]}`)
	if code != 400 || !strings.Contains(body, "equals") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestReleaseWithStoredConditionThatNeverMatchesAdvances(t *testing.T) {
	app, srv := releaseSetup(t)
	protect(t, srv, "default", "production", 1)
	_, err := app.db.Exec(`UPDATE release_templates SET milestones=? WHERE key='gradual'`, `[{"name":"First","rules":[`+misspelledRule+`],"advance_after":""},{"name":"All","rules":[`+misspelledRule+`],"advance_after":""}]`)
	mustNil(t, err)
	plan := startPlan(t, srv, `{"template":"gradual"}`)
	approveAndApply(t, app, srv, *plan.PendingCR)
	next := act(t, srv, "advance", 200)
	approveAndApply(t, app, srv, *next.PendingCR)
	if now := planNow(t, app); now.Current != 1 {
		t.Fatalf("%+v", now)
	}
}

func TestTemplateAndActionSetKeepStoredConditionThatNeverMatches(t *testing.T) {
	app, srv := newTestApp(t)
	mkEndpoint(t, srv, "alertmanager")
	account := seedKillSwitch(t, app, srv, "admin")
	template := `{"name":"Slow","milestones":[{"name":"First","rules":[` + misspelledRule + `]}]}`
	put(t, srv, "/api/release-templates/slow", strings.Replace(template, "equals", "eq", 1))
	actions := actionSetBody(account, 0)
	put(t, srv, "/api/action-sets/kill-checkout", actions)
	_, err := app.db.Exec(`UPDATE release_templates SET milestones=replace(milestones,'"eq"','"equals"')`)
	mustNil(t, err)
	_, err = app.db.Exec(`UPDATE action_sets SET filters=replace(filters,'"eq"','"equals"')`)
	mustNil(t, err)
	put(t, srv, "/api/release-templates/slow", strings.Replace(template, "Slow", "Slower", 1))
	put(t, srv, "/api/action-sets/kill-checkout", strings.ReplaceAll(actions, `"op":"eq"`, `"op":"equals"`))
}

func TestInvalidConditionDoesNotRevealHiddenFlag(t *testing.T) {
	app, srv := newTestApp(t)
	put(t, srv, "/api/environments/production", `{"name":"Production"}`)
	put(t, srv, "/api/projects/secret", `{"name":"Secret","visibility":"private"}`)
	put(t, srv, "/api/flags/hidden", `{"project":"secret"}`)
	viewer, _ := newUser(t, app, "viewer@example.com", "viewer")
	for _, flag := range []string{"hidden", "absent"} {
		code, body := doUser(t, srv, viewer, "PUT", "/api/environments/production/flags/"+flag, `{"enabled":true,"default":true,"rules":[`+misspelledRule+`]}`)
		if code != 404 {
			t.Errorf("%s: %d %s", flag, code, body)
		}
	}
}
