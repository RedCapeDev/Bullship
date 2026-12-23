package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/internal/store"
)

func TestStateVersionIncrements(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	if got := stateOf(t, a, "production", "f").Version; got != 1 {
		t.Fatalf("version = %d, want 1", got)
	}
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true,"version":99}`)
	if got := stateOf(t, a, "production", "f").Version; got != 2 {
		t.Fatalf("version = %d, want 2 (input ignored)", got)
	}
}

func TestCRSettingsRoundTrip(t *testing.T) {
	_, srv := newTestApp(t)
	path := "/api/projects/default/environments/production/change-requests"
	if code, body := do(t, srv, http.MethodGet, path, ""); code != http.StatusOK ||
		strings.TrimSpace(body) != `{"project":"default","env":"production","enabled":false,"required_approvals":1}` {
		t.Fatalf("default settings: %d %s", code, body)
	}
	if code, _ := do(t, srv, http.MethodPut, path, `{"enabled":true,"required_approvals":0}`); code != http.StatusBadRequest {
		t.Fatalf("approvals 0: %d, want 400", code)
	}
	if code, _ := do(t, srv, http.MethodPut, path, `{"enabled":true,"required_approvals":2}`); code != http.StatusOK {
		t.Fatalf("put: %d", code)
	}
	if _, body := do(t, srv, http.MethodGet, path, ""); !strings.Contains(body, `"enabled":true,"required_approvals":2`) {
		t.Fatalf("got %s", body)
	}
	if code, _ := do(t, srv, http.MethodPut, "/api/projects/default/environments/nope/change-requests", `{"enabled":true,"required_approvals":1}`); code != http.StatusNotFound {
		t.Fatalf("unknown env: %d, want 404", code)
	}
	if code, _ := do(t, srv, http.MethodPut, "/api/projects/nope/environments/production/change-requests", `{"enabled":true,"required_approvals":1}`); code != http.StatusNotFound {
		t.Fatalf("unknown project: %d, want 404", code)
	}
}

func TestCRSettingsNeedProjectManage(t *testing.T) {
	a, srv := newTestApp(t)
	token, _ := newUser(t, a, "viewer@example.test", "viewer")
	code, _ := doUser(t, srv, token, http.MethodPut, "/api/projects/default/environments/production/change-requests", `{"enabled":true,"required_approvals":1}`)
	if code != http.StatusForbidden {
		t.Fatalf("viewer PUT: %d, want 403", code)
	}
}

func TestProtectedEnvRejectsDirectWrites(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	protect(t, srv, "default", "production", 1)
	code, body := do(t, srv, http.MethodPut, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	if code != http.StatusConflict || !strings.Contains(body, "change request required") {
		t.Fatalf("got %d %q", code, body)
	}
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/environments/staging/flags/f", `{"enabled":true,"default":true}`)
	if stateOf(t, a, "production", "f").Enabled {
		t.Fatal("protected write leaked")
	}
}

func TestProtectionIsPerProject(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/projects/p2", `{"name":"P2"}`)
	put(t, srv, "/api/flags/g", `{"description":"x","project":"p2"}`)
	protect(t, srv, "default", "production", 1)
	put(t, srv, "/api/environments/production/flags/g", `{"enabled":true,"default":true}`)
}

func TestClearStateAndBypass(t *testing.T) {
	a, srv := newTestApp(t)
	ctx := context.Background()
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/environments/staging/flags/f", `{"enabled":true,"default":true}`)
	protect(t, srv, "default", "production", 1)
	if err := a.store.ClearState(ctx, "production", "f"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("protected ClearState: %v", err)
	}
	if err := a.store.PutState(ctx, "production", "f", store.State{}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("protected PutState: %v", err)
	}
	if err := a.store.ClearState(withCRBypass(ctx), "production", "f"); err != nil {
		t.Fatal(err)
	}
	if got := stateOf(t, a, "production", "f"); got.Enabled || got.Version != 0 {
		t.Fatalf("production after clear: %+v", got)
	}
	if !stateOf(t, a, "staging", "f").Enabled {
		t.Fatal("clear touched staging")
	}
}

func TestDeleteFlagGuard(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":true}`)
	protect(t, srv, "default", "production", 1)
	if code, _ := do(t, srv, http.MethodDelete, "/api/flags/f", ""); code != http.StatusConflict {
		t.Fatalf("delete enabled+protected: %d, want 409", code)
	}
	if err := a.store.ClearState(withCRBypass(context.Background()), "production", "f"); err != nil {
		t.Fatal(err)
	}
	if code, _ := do(t, srv, http.MethodDelete, "/api/flags/f", ""); code/100 != 2 {
		t.Fatalf("delete after clear: %d", code)
	}
}

func TestDeleteEnvDropsSettings(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/environments/qa", `{"name":"QA"}`)
	protect(t, srv, "default", "qa", 1)
	if code, _ := do(t, srv, http.MethodDelete, "/api/environments/qa", ""); code/100 != 2 {
		t.Fatalf("delete env: %d", code)
	}
	put(t, srv, "/api/environments/qa", `{"name":"QA"}`)
	if got := a.store.CRSettings("default", "qa"); got.Enabled {
		t.Fatal("recreated env inherited protection")
	}
}

func TestCRTransitions(t *testing.T) {
	states := []string{"draft", "in_review", "approved", "scheduled", "applied", "rejected", "cancelled", "conflict", "failed"}
	actions := []string{"submit", "approve", "reject", "cancel", "apply", "schedule", "run", "edit"}
	legal := map[[2]string]string{
		{"draft", "submit"}: "in_review", {"draft", "cancel"}: "cancelled", {"draft", "edit"}: "draft",
		{"in_review", "approve"}: "in_review", {"in_review", "reject"}: "rejected", {"in_review", "cancel"}: "cancelled", {"in_review", "edit"}: "in_review",
		{"approved", "reject"}: "rejected", {"approved", "cancel"}: "cancelled", {"approved", "apply"}: "applied",
		{"approved", "schedule"}: "scheduled", {"approved", "edit"}: "in_review",
		{"scheduled", "reject"}: "rejected", {"scheduled", "cancel"}: "cancelled", {"scheduled", "run"}: "applied",
	}
	for _, state := range states {
		for _, action := range actions {
			got, err := crNext(state, action, 1, 2)
			if want, ok := legal[[2]string{state, action}]; ok {
				if err != nil || got != want {
					t.Errorf("%s+%s = %q, %v; want %q", state, action, got, err, want)
				}
			} else if !errors.Is(err, store.ErrConflict) {
				t.Errorf("%s+%s = %q, %v; want ErrConflict", state, action, got, err)
			}
		}
	}
	if got, _ := crNext("in_review", "approve", 2, 2); got != "approved" {
		t.Errorf("approve at quorum = %q", got)
	}
	if _, err := crNext("draft", "bogus", 0, 1); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("unknown action: %v", err)
	}
	if _, err := crNext("bogus", "submit", 0, 1); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("unknown state: %v", err)
	}
}

func TestCRCreateValidation(t *testing.T) {
	_, srv := crSetup(t, 1)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	set := `{"op":"set_state","flag":"f","payload":{"enabled":true,"default":true}}`
	cases := []struct {
		name, body string
		want       int
	}{
		{"ok", `{"project":"default","env":"production","title":"t","changes":[` + set + `]}`, 200},
		{"unprotected env", `{"project":"default","env":"staging","title":"t","changes":[` + set + `]}`, 409},
		{"unknown env", `{"project":"default","env":"nope","title":"t","changes":[` + set + `]}`, 404},
		{"empty title", `{"project":"default","env":"production","title":"","changes":[` + set + `]}`, 400},
		{"no changes", `{"project":"default","env":"production","title":"t","changes":[]}`, 400},
		{"unknown flag", `{"project":"default","env":"production","title":"t","changes":[{"op":"clear_state","flag":"zz"}]}`, 404},
		{"duplicate flag", `{"project":"default","env":"production","title":"t","changes":[` + set + `,` + set + `]}`, 400},
		{"bad op", `{"project":"default","env":"production","title":"t","changes":[{"op":"delete","flag":"f"}]}`, 400},
		{"set without payload", `{"project":"default","env":"production","title":"t","changes":[{"op":"set_state","flag":"f"}]}`, 400},
		{"clear with payload", `{"project":"default","env":"production","title":"t","changes":[{"op":"clear_state","flag":"f","payload":{"enabled":true}}]}`, 400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, body := do(t, srv, http.MethodPost, "/api/change-requests", tc.body); got != tc.want {
				t.Fatalf("got %d %s, want %d", got, body, tc.want)
			}
		})
	}
}

func TestCRCreateRecordsBaseVersion(t *testing.T) {
	a, srv := crSetup(t, 1)
	put(t, srv, "/api/flags/g", `{"description":"x"}`)
	if err := a.store.PutState(withCRBypass(context.Background()), "production", "f", store.State{Enabled: true, Default: json.RawMessage("true")}); err != nil {
		t.Fatal(err)
	}
	body := `{"project":"default","env":"production","title":"t","changes":[` +
		`{"op":"set_state","flag":"f","payload":{"enabled":false,"default":false}},{"op":"clear_state","flag":"g"}]}`
	cr := createCR(t, srv, "", body)
	if cr.State != "draft" || cr.Changes[0].BaseVersion != 1 || cr.Changes[1].BaseVersion != 0 {
		t.Fatalf("%+v", cr)
	}
}

func TestCRApprovalFlow(t *testing.T) {
	a, srv := crSetup(t, 2)
	alice, _ := newUser(t, a, "alice-cr@example.test", "admin")
	bob, _ := newUser(t, a, "bob-cr@example.test", "admin")
	carol, _ := newUser(t, a, "carol-cr@example.test", "admin")
	viewer, _ := newUser(t, a, "viewer-cr@example.test", "viewer")
	cr := createCR(t, srv, alice, crBody("f"))
	if code, _ := crAct(t, srv, alice, cr.ID, "approve", ""); code != 409 {
		t.Fatalf("approve draft: %d, want 409", code)
	}
	if code, _ := crAct(t, srv, alice, cr.ID, "submit", ""); code != 200 {
		t.Fatalf("submit: %d", code)
	}
	for _, tc := range []struct {
		who, token string
		want       int
	}{
		{"author", alice, 403}, {"viewer", viewer, 403}, {"api key", "", 403}, {"bob", bob, 200}, {"bob again", bob, 409},
	} {
		code, _ := crAct(t, srv, tc.token, cr.ID, "approve", "")
		if code != tc.want {
			t.Errorf("%s approve: %d, want %d", tc.who, code, tc.want)
		}
	}
	if got := createGet(t, srv, cr.ID); got.State != "in_review" || len(got.Approvals) != 1 {
		t.Fatalf("after 1 approval: %+v", got)
	}
	if code, body := crAct(t, srv, carol, cr.ID, "approve", ""); code != 200 {
		t.Fatalf("second approval: %d %s", code, body)
	}
	if got := createGet(t, srv, cr.ID); got.State != "approved" || len(got.Approvals) != 2 {
		t.Fatalf("after quorum: %+v", got)
	}
}

func TestCREditResetsApprovals(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-edit-cr@example.test", "editor")
	bob, _ := newUser(t, a, "bob-edit-cr@example.test", "admin")
	cr := createCR(t, srv, alice, crBody("f"))
	crAct(t, srv, alice, cr.ID, "submit", "")
	crAct(t, srv, bob, cr.ID, "approve", "")
	if code, _ := doUser(t, srv, bob, http.MethodPut, "/api/change-requests/"+itoa(cr.ID), crBody("f")); code != 403 {
		t.Fatalf("non-author edit: %d, want 403", code)
	}
	body := `{"title":"v2","changes":[{"op":"clear_state","flag":"f"}]}`
	if code, response := doUser(t, srv, alice, http.MethodPut, "/api/change-requests/"+itoa(cr.ID), body); code != 200 {
		t.Fatalf("edit: %d %s", code, response)
	}
	got := createGet(t, srv, cr.ID)
	if got.State != "in_review" || len(got.Approvals) != 0 || got.Title != "v2" || got.Changes[0].Op != "clear_state" {
		t.Fatalf("after edit: %+v", got)
	}
}

func TestCRRejectCancelAndRead(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-read-cr@example.test", "editor")
	eve, _ := newUser(t, a, "eve-read-cr@example.test", "editor")
	bob, _ := newUser(t, a, "bob-read-cr@example.test", "admin")
	one := createCR(t, srv, alice, crBody("f"))
	if code, _ := crAct(t, srv, eve, one.ID, "cancel", ""); code != 403 {
		t.Fatalf("stranger cancel: %d, want 403", code)
	}
	crAct(t, srv, alice, one.ID, "cancel", "")
	two := createCR(t, srv, alice, crBody("f"))
	crAct(t, srv, alice, two.ID, "submit", "")
	if code, body := crAct(t, srv, bob, two.ID, "reject", ""); code != 200 {
		t.Fatalf("reject: %d %s", code, body)
	}
	if _, body := do(t, srv, http.MethodGet, "/api/change-requests?state=rejected", ""); !strings.Contains(body, `"id":`+itoa(two.ID)) || strings.Contains(body, `"id":`+itoa(one.ID)+",") {
		t.Fatalf("filter: %s", body)
	}
	if code, _ := do(t, srv, http.MethodGet, "/api/change-requests/9999", ""); code != 404 {
		t.Fatalf("unknown id: %d", code)
	}
	if code, _ := do(t, srv, http.MethodGet, "/api/change-requests/abc", ""); code != 400 {
		t.Fatalf("bad id: %d", code)
	}
	if code, _ := crAct(t, srv, bob, two.ID, "frobnicate", ""); code != 400 {
		t.Fatalf("unknown action: %d, want 400", code)
	}
}

func TestCRAuditEvents(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-audit-cr@example.test", "editor")
	bob, _ := newUser(t, a, "bob-audit-cr@example.test", "admin")
	cr := createCR(t, srv, alice, crBody("f"))
	crAct(t, srv, alice, cr.ID, "submit", "")
	crAct(t, srv, bob, cr.ID, "approve", "")
	events, err := a.store.Events(store.EventQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, event := range events {
		seen[event.Type] = true
	}
	for _, typ := range []string{"cr.created", "cr.submitted", "cr.approved"} {
		if !seen[typ] {
			t.Errorf("missing event %s", typ)
		}
	}
}

func crSetup(t *testing.T, approvals int) (*App, *httptest.Server) {
	t.Helper()
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"test flag"}`)
	protect(t, srv, "default", "production", approvals)
	return a, srv
}

func crBody(flag string) string {
	return fmt.Sprintf(`{"project":"default","env":"production","title":"Change %s","changes":[{"op":"set_state","flag":%q,"payload":{"enabled":true,"default":true}}]}`, flag, flag)
}

func createCR(t *testing.T, srv *httptest.Server, token, body string) ChangeRequest {
	t.Helper()
	var code int
	var response string
	if token == "" {
		code, response = do(t, srv, http.MethodPost, "/api/change-requests", body)
	} else {
		code, response = doUser(t, srv, token, http.MethodPost, "/api/change-requests", body)
	}
	if code != http.StatusOK {
		t.Fatalf("create CR: %d %s", code, response)
	}
	var cr ChangeRequest
	if err := json.Unmarshal([]byte(response), &cr); err != nil {
		t.Fatal(err)
	}
	return cr
}

func createGet(t *testing.T, srv *httptest.Server, id int64) ChangeRequest {
	t.Helper()
	code, body := do(t, srv, http.MethodGet, "/api/change-requests/"+itoa(id), "")
	if code != http.StatusOK {
		t.Fatalf("get CR: %d %s", code, body)
	}
	var cr ChangeRequest
	if err := json.Unmarshal([]byte(body), &cr); err != nil {
		t.Fatal(err)
	}
	return cr
}

func crAct(t *testing.T, srv *httptest.Server, token string, id int64, action, body string) (int, string) {
	t.Helper()
	path := "/api/change-requests/" + itoa(id) + "/" + action
	if token == "" {
		return do(t, srv, http.MethodPost, path, body)
	}
	return doUser(t, srv, token, http.MethodPost, path, body)
}

func itoa(id int64) string {
	return strconv.FormatInt(id, 10)
}

func newUser(t *testing.T, a *App, email, rootRole string) (string, int64) {
	t.Helper()
	user, err := a.authz.CreateUser(context.Background(), email, email, "correct-horse-battery", rootRole)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := a.authz.Login(context.Background(), email, "correct-horse-battery", "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	return token, user.ID
}

func doUser(t *testing.T, srv *httptest.Server, token, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: "bullship_session", Value: token})
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(data)
}

func stateOf(t *testing.T, a *App, env, flag string) store.State {
	t.Helper()
	state, ok := a.store.StateOf(env, flag)
	if !ok {
		return store.State{}
	}
	return state
}

func protect(t *testing.T, srv *httptest.Server, project, env string, approvals int) {
	t.Helper()
	body, err := json.Marshal(CRSettings{Enabled: true, RequiredApprovals: approvals})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/projects/" + project + "/environments/" + env + "/change-requests"
	if code, response := do(t, srv, http.MethodPut, path, string(body)); code != http.StatusOK {
		t.Fatalf("protect %s/%s: %d %s", project, env, code, response)
	}
}
