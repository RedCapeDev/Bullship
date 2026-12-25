package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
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
	if code, _ := do(t, srv, http.MethodDelete, "/api/environments/qa", ""); code != http.StatusConflict {
		t.Fatalf("delete protected env: %d, want 409", code)
	}
	unprotect(t, srv, "default", "qa")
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

func TestCRExpectedVersion(t *testing.T) {
	a, srv := crSetup(t, 1)
	if err := a.store.PutState(withCRBypass(bg), "production", "f", store.State{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	body := func(version int) string {
		return fmt.Sprintf(`{"project":"default","env":"production","title":"t","changes":[{"op":"clear_state","flag":"f","expected_version":%d}]}`, version)
	}
	if code, answer := do(t, srv, http.MethodPost, "/api/change-requests", body(0)); code != http.StatusConflict {
		t.Fatalf("stale create: %d %s, want 409", code, answer)
	}
	cr := createCR(t, srv, "", body(1))
	if cr.Changes[0].BaseVersion != 1 || cr.Changes[0].ExpectedVersion != nil {
		t.Fatalf("%+v", cr.Changes[0])
	}
	if err := a.store.PutState(withCRBypass(bg), "production", "f", store.State{}); err != nil {
		t.Fatal(err)
	}
	path := "/api/change-requests/" + itoa(cr.ID)
	if code, answer := do(t, srv, http.MethodPut, path, body(1)); code != http.StatusConflict {
		t.Fatalf("stale edit: %d %s, want 409", code, answer)
	}
	if got := createGet(t, srv, cr.ID).Changes[0].BaseVersion; got != 1 {
		t.Fatalf("a refused edit moved the base version to %d", got)
	}
	if code, answer := do(t, srv, http.MethodPut, path, body(2)); code != http.StatusOK {
		t.Fatalf("edit: %d %s", code, answer)
	}
	if got := createGet(t, srv, cr.ID).Changes[0].BaseVersion; got != 2 {
		t.Fatalf("base version %d, want 2", got)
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

func TestCRApplyAtomic(t *testing.T) {
	a, srv := crSetup(t, 1)
	put(t, srv, "/api/flags/g", `{"description":"second flag"}`)
	alice, _ := newUser(t, a, "alice-apply-cr@example.test", "editor")
	bob, _ := newUser(t, a, "bob-apply-cr@example.test", "admin")
	body := `{"project":"default","env":"production","title":"both","changes":[` +
		`{"op":"set_state","flag":"f","payload":{"enabled":true,"default":true}},{"op":"set_state","flag":"g","payload":{"enabled":true,"default":true}}]}`
	cr := approved(t, srv, alice, bob, body)
	if code, response := crAct(t, srv, alice, cr.ID, "apply", ""); code != 200 {
		t.Fatalf("apply: %d %s", code, response)
	}
	for _, flag := range []string{"f", "g"} {
		if state := stateOf(t, a, "production", flag); !state.Enabled || state.Version != 1 {
			t.Fatalf("%s: %+v", flag, state)
		}
	}
	if got := createGet(t, srv, cr.ID); got.State != "applied" {
		t.Fatalf("state %q", got.State)
	}
	if code, _ := do(t, srv, http.MethodPut, "/api/environments/production/flags/f", `{"enabled":false}`); code != 409 {
		t.Fatalf("direct write after apply: %d", code)
	}
	if code, _ := crAct(t, srv, alice, cr.ID, "apply", ""); code != 409 {
		t.Fatalf("second apply: %d, want 409", code)
	}
}

func TestCRApplyConflict(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-conflict-cr@example.test", "editor")
	bob, _ := newUser(t, a, "bob-conflict-cr@example.test", "admin")
	first := approved(t, srv, alice, bob, crBody("f"))
	second := approved(t, srv, alice, bob, crBody("f"))
	if code, _ := crAct(t, srv, alice, first.ID, "apply", ""); code != 200 {
		t.Fatalf("first apply: %d", code)
	}
	if code, _ := crAct(t, srv, alice, second.ID, "apply", ""); code != 409 {
		t.Fatalf("second apply: %d, want 409", code)
	}
	got := createGet(t, srv, second.ID)
	if got.State != "conflict" || !strings.Contains(got.Error, "f") {
		t.Fatalf("%+v", got)
	}
	if state := stateOf(t, a, "production", "f"); state.Version != 1 {
		t.Fatalf("conflicting change modified flag: %+v", state)
	}
}

func TestCRApplyConflictAllOrNothing(t *testing.T) {
	a, srv := crSetup(t, 1)
	put(t, srv, "/api/flags/g", `{"description":"second flag"}`)
	alice, _ := newUser(t, a, "alice-all-or-nothing@example.test", "editor")
	bob, _ := newUser(t, a, "bob-all-or-nothing@example.test", "admin")
	body := `{"project":"default","env":"production","title":"both","changes":[` +
		`{"op":"set_state","flag":"f","payload":{"enabled":true,"default":true}},{"op":"set_state","flag":"g","payload":{"enabled":true,"default":true}}]}`
	cr := approved(t, srv, alice, bob, body)
	bypassPut(t, a, "production", "g", store.State{Default: json.RawMessage("false")})
	if code, _ := crAct(t, srv, alice, cr.ID, "apply", ""); code != 409 {
		t.Fatalf("apply: %d, want 409", code)
	}
	if state := stateOf(t, a, "production", "f"); state.Enabled || state.Version != 0 {
		t.Fatalf("f changed: %+v", state)
	}
	if got := createGet(t, srv, cr.ID); got.State != "conflict" {
		t.Fatalf("state %q", got.State)
	}
}

func TestCRApplyFailureRollsBack(t *testing.T) {
	a, srv := crSetup(t, 1)
	put(t, srv, "/api/flags/g", `{"description":"second flag"}`)
	alice, _ := newUser(t, a, "alice-fail-cr@example.test", "editor")
	bob, _ := newUser(t, a, "bob-fail-cr@example.test", "admin")
	body := `{"project":"default","env":"production","title":"both","changes":[` +
		`{"op":"set_state","flag":"f","payload":{"enabled":true,"default":true}},{"op":"set_state","flag":"g","payload":{"enabled":true,"default":true}}]}`
	cr := approved(t, srv, alice, bob, body)
	if code, _ := do(t, srv, http.MethodDelete, "/api/flags/g", ""); code/100 != 2 {
		t.Fatalf("delete g: %d", code)
	}
	if code, _ := crAct(t, srv, alice, cr.ID, "apply", ""); code != 409 {
		t.Fatalf("apply: %d, want 409", code)
	}
	got := createGet(t, srv, cr.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "g") {
		t.Fatalf("%+v", got)
	}
	if state := stateOf(t, a, "production", "f"); state.Enabled || state.Version != 0 {
		t.Fatalf("f applied despite failure: %+v", state)
	}
}

func TestCRScheduleAndRun(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-schedule-cr@example.test", "editor")
	bob, _ := newUser(t, a, "bob-schedule-cr@example.test", "admin")
	cr := approved(t, srv, alice, bob, crBody("f"))
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if code, _ := crAct(t, srv, alice, cr.ID, "schedule", `{"scheduled_at":"`+past+`"}`); code != 400 {
		t.Fatalf("past schedule: %d, want 400", code)
	}
	future := time.Now().Add(500 * time.Millisecond).UTC().Format(time.RFC3339Nano)
	if code, body := crAct(t, srv, alice, cr.ID, "schedule", `{"scheduled_at":"`+future+`"}`); code != 200 {
		t.Fatalf("schedule: %d %s", code, body)
	}
	scheduled := createGet(t, srv, cr.ID)
	if scheduled.State != "scheduled" || scheduled.ScheduledAt == nil {
		t.Fatalf("scheduled CR: %+v", scheduled)
	}
	var kind, jobState string
	if err := a.db.QueryRow(`SELECT kind,state FROM jobs WHERE ref=?`, itoa(cr.ID)).Scan(&kind, &jobState); err != nil || kind != "cr.apply" || jobState != "pending" {
		t.Fatalf("job kind/state=%q/%q err=%v", kind, jobState, err)
	}
	waitForCR(t, 5*time.Second, func() bool {
		got, err := a.store.GetChangeRequest(cr.ID)
		if err != nil || got.State != "applied" {
			return false
		}
		state := stateOf(t, a, "production", "f")
		return state.Enabled && state.Version == 1
	})
	if state := stateOf(t, a, "production", "f"); !state.Enabled || state.Version != 1 {
		t.Fatalf("scheduled state: %+v", state)
	}
	if err := a.db.QueryRow(`SELECT state FROM jobs WHERE ref=?`, itoa(cr.ID)).Scan(&jobState); err != nil || jobState != "done" {
		t.Fatalf("job state=%q err=%v", jobState, err)
	}
}

func scheduledBody(at time.Time) string {
	return strings.TrimSuffix(crBody("f"), "}") + `,"scheduled_at":"` + at.UTC().Format(time.RFC3339Nano) + `"}`
}

func makeDue(t *testing.T, a *App) {
	t.Helper()
	_, err := a.db.Exec(`UPDATE jobs SET due_at=0 WHERE state='pending'`)
	mustNil(t, err)
	a.sched.Every("wake", time.Hour, func(context.Context) error { return nil })
}

func TestCRScheduleWithoutApproval(t *testing.T) {
	live := store.State{Enabled: true, Default: json.RawMessage(`false`)}
	for _, tt := range []struct {
		name    string
		before  func(*testing.T, *App, *httptest.Server)
		state   string
		enabled bool
		errText string
	}{
		{"nothing changed", func(*testing.T, *App, *httptest.Server) {}, "applied", true, ""},
		{"flag changed", func(t *testing.T, a *App, _ *httptest.Server) {
			mustNil(t, a.store.PutState(bg, "production", "f", live))
			mustNil(t, a.store.PutState(bg, "production", "f", store.State{}))
		}, "conflict", false, "version moved"},
		{"flag created again", func(t *testing.T, a *App, srv *httptest.Server) {
			if code, body := do(t, srv, "DELETE", "/api/flags/f", ""); code != 200 {
				t.Fatalf("delete: %d %s", code, body)
			}
			_, err := a.db.Exec(`UPDATE change_requests SET updated_at=?`, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano))
			mustNil(t, err)
			put(t, srv, "/api/flags/f", `{}`)
		}, "conflict", false, "created again"},
		{"segment changed", func(t *testing.T, _ *App, srv *httptest.Server) {
			put(t, srv, "/api/segments/s", `{"project":"default","conditions":[{"attr":"plan","op":"eq","value":"free"}]}`)
		}, "conflict", false, "segment changed"},
		{"approval turned on", func(t *testing.T, _ *App, srv *httptest.Server) {
			protect(t, srv, "default", "production", 1)
		}, "failed", false, "requires 1 approvals"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, srv := newTestApp(t)
			put(t, srv, "/api/flags/f", `{}`)
			put(t, srv, "/api/segments/s", `{"project":"default","conditions":[{"attr":"plan","op":"eq","value":"pro"}]}`)
			body := strings.Replace(scheduledBody(time.Now().Add(time.Hour)), `"default":true`, `"default":true,"rules":[{"segments":["s"],"value":true}]`, 1)
			cr := createCR(t, srv, "", body)
			if got := createGet(t, srv, cr.ID); cr.State != "scheduled" || got.State != "scheduled" || got.ScheduledAt == nil {
				t.Fatalf("created %+v, stored %+v", cr, got)
			}
			if stateOf(t, a, "production", "f").Enabled {
				t.Fatal("applied before the time")
			}
			tt.before(t, a, srv)
			makeDue(t, a)
			waitForCR(t, 5*time.Second, func() bool { return createGet(t, srv, cr.ID).State != "scheduled" })
			got := createGet(t, srv, cr.ID)
			if got.State != tt.state || !strings.Contains(got.Error, tt.errText) || stateOf(t, a, "production", "f").Enabled != tt.enabled {
				t.Fatalf("request %+v, flag %+v", got, stateOf(t, a, "production", "f"))
			}
			result := "failed"
			if tt.enabled {
				result = "ok"
			}
			waitForCR(t, 5*time.Second, func() bool { return workRuns(t, a, "cr.apply", result) == "1" })
			events, err := a.store.Events(store.EventQuery{Type: "cr.scheduled"})
			if err != nil || len(events) != 1 {
				t.Fatalf("cr.scheduled events: %+v %v", events, err)
			}
		})
	}
}

func TestCRScheduleWithoutApprovalRefusals(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{}`)
	future := time.Now().Add(time.Hour)
	editor, _ := newUser(t, a, "editor-schedule@example.test", "editor")
	other, _ := newUser(t, a, "other-schedule@example.test", "editor")
	viewer, _ := newUser(t, a, "viewer-schedule@example.test", "viewer")
	post := func(token, body string) int {
		code, _ := doUser(t, srv, token, http.MethodPost, "/api/change-requests", body)
		return code
	}
	if code := post(editor, scheduledBody(time.Now().Add(-time.Minute))); code != 400 {
		t.Errorf("past time: %d, want 400", code)
	}
	if code := post(editor, strings.Replace(scheduledBody(future), `{"project"`, `{"state":"draft","project"`, 1)); code != 400 {
		t.Errorf("with a state: %d, want 400", code)
	}
	if code := post(viewer, scheduledBody(future)); code != 403 {
		t.Errorf("viewer: %d, want 403", code)
	}
	var left int
	mustNil(t, a.db.QueryRow(`SELECT (SELECT count(*) FROM change_requests) + (SELECT count(*) FROM jobs WHERE kind='cr.apply')`).Scan(&left))
	if left != 0 {
		t.Errorf("%d rows left by refused requests", left)
	}

	cr := createCR(t, srv, editor, scheduledBody(future))
	if code, _ := crAct(t, srv, viewer, cr.ID, "cancel", ""); code != 403 {
		t.Errorf("viewer cancels: %d, want 403", code)
	}
	if code, body := crAct(t, srv, other, cr.ID, "cancel", ""); code != 200 {
		t.Errorf("another editor cancels: %d %s", code, body)
	}

	protect(t, srv, "default", "production", 1)
	if code := post(editor, scheduledBody(future)); code != 400 {
		t.Errorf("protected environment: %d, want 400", code)
	}
	admin, _ := newUser(t, a, "admin-schedule@example.test", "admin")
	reviewed := approved(t, srv, editor, admin, crBody("f"))
	if code, body := crAct(t, srv, editor, reviewed.ID, "schedule", `{"scheduled_at":"`+future.UTC().Format(time.RFC3339)+`"}`); code != 200 {
		t.Fatalf("schedule: %d %s", code, body)
	}
	if code, _ := crAct(t, srv, other, reviewed.ID, "cancel", ""); code != 403 {
		t.Errorf("another editor cancels an approved request: %d, want 403", code)
	}
}

func TestCRScheduledCancelCancelsJob(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-cancel-scheduled@example.test", "editor")
	bob, _ := newUser(t, a, "bob-cancel-scheduled@example.test", "admin")
	cr := approved(t, srv, alice, bob, crBody("f"))
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if code, body := crAct(t, srv, alice, cr.ID, "schedule", `{"scheduled_at":"`+future+`"}`); code != 200 {
		t.Fatalf("schedule: %d %s", code, body)
	}
	if got := createGet(t, srv, cr.ID); got.State != "scheduled" {
		t.Fatalf("scheduled state: %+v", got)
	}
	var jobID int64
	if err := a.db.QueryRow(`SELECT job_id FROM change_requests WHERE id=?`, cr.ID).Scan(&jobID); err != nil || jobID == 0 {
		t.Fatalf("job id=%d err=%v", jobID, err)
	}
	if code, body := crAct(t, srv, alice, cr.ID, "cancel", ""); code != 200 {
		t.Fatalf("cancel: %d %s", code, body)
	}
	var jobState string
	if err := a.db.QueryRow(`SELECT state FROM jobs WHERE id=?`, jobID).Scan(&jobState); err != nil || jobState != "cancelled" {
		t.Fatalf("job state=%q err=%v", jobState, err)
	}
}

func TestOnChangeRequestFiresInsideTransaction(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-hook-cr@example.test", "editor")
	bob, _ := newUser(t, a, "bob-hook-cr@example.test", "admin")
	var got []string
	a.OnChangeRequest(func(ctx context.Context, tx *sql.Tx, cr ChangeRequest) {
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM change_requests WHERE id=?`, cr.ID).Scan(&state); err != nil || state != cr.State {
			t.Errorf("hook saw state %q, CR state %q, err=%v", state, cr.State, err)
		}
		got = append(got, cr.State)
	})
	rejected := createCR(t, srv, alice, crBody("f"))
	crAct(t, srv, alice, rejected.ID, "submit", "")
	crAct(t, srv, bob, rejected.ID, "reject", "")
	applied := approved(t, srv, alice, bob, crBody("f"))
	crAct(t, srv, alice, applied.ID, "apply", "")
	if strings.Join(got, ",") != "rejected,applied" {
		t.Fatalf("hook states %v", got)
	}
}

func TestAppCreateChangeRequestInReview(t *testing.T) {
	a, _ := crSetup(t, 1)
	var cr ChangeRequest
	err := a.withTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		cr, err = a.CreateChangeRequest(context.Background(), tx, ChangeRequest{
			Project: "default", Env: "production", Title: "direct create", State: "in_review",
			Changes: []Change{{Op: "set_state", Flag: "f", Payload: &store.State{Enabled: true, Default: json.RawMessage("true")}}},
		})
		return err
	})
	if err != nil || cr.ID == 0 || cr.State != "in_review" {
		t.Fatalf("CR=%+v err=%v", cr, err)
	}
	err = a.withTx(context.Background(), func(tx *sql.Tx) error {
		_, err := a.CreateChangeRequest(context.Background(), tx, ChangeRequest{Project: "default", Env: "production", Title: "invalid", State: "applied"})
		return err
	})
	if !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("invalid initial state: %v", err)
	}
}

func TestCRRunIgnoresNonScheduled(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-nonscheduled-cr@example.test", "editor")
	cr := createCR(t, srv, alice, crBody("f"))
	if code, _ := crAct(t, srv, alice, cr.ID, "cancel", ""); code != 200 {
		t.Fatalf("cancel: %d", code)
	}
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	jobID, err := a.sched.Schedule(context.Background(), tx, "cr.apply", itoa(cr.ID), time.Now())
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	waitForCR(t, 5*time.Second, func() bool {
		state, _ := queryJobState(a, jobID)
		return state == "done"
	})
	if got := createGet(t, srv, cr.ID); got.State != "cancelled" {
		t.Fatalf("CR state: %+v", got)
	}
	if state := stateOf(t, a, "production", "f"); state.Enabled {
		t.Fatal("cancelled CR was applied")
	}
}

func queryJobState(a *App, id int64) (string, error) {
	var state string
	err := a.db.QueryRow(`SELECT state FROM jobs WHERE id=?`, id).Scan(&state)
	return state, err
}

func TestAppWithTxAfterCommitOnly(t *testing.T) {
	a, _ := newTestApp(t)
	var ran int
	err := a.withTx(context.Background(), func(tx *sql.Tx) error {
		a.sched.AfterCommit(tx, func() { ran++ })
		if ran != 0 {
			t.Fatal("callback ran before commit")
		}
		return nil
	})
	if err != nil || ran != 1 {
		t.Fatalf("commit err=%v callbacks=%d", err, ran)
	}
	err = a.withTx(context.Background(), func(tx *sql.Tx) error {
		a.sched.AfterCommit(tx, func() { ran += 10 })
		return errors.New("rollback")
	})
	if err == nil || ran != 1 {
		t.Fatalf("rollback err=%v callbacks=%d", err, ran)
	}
}

func approved(t *testing.T, srv *httptest.Server, authorToken, approverToken, body string) ChangeRequest {
	t.Helper()
	cr := createCR(t, srv, authorToken, body)
	if code, response := crAct(t, srv, authorToken, cr.ID, "submit", ""); code != 200 {
		t.Fatalf("submit: %d %s", code, response)
	}
	if code, response := crAct(t, srv, approverToken, cr.ID, "approve", ""); code != 200 {
		t.Fatalf("approve: %d %s", code, response)
	}
	return createGet(t, srv, cr.ID)
}

func bypassPut(t *testing.T, a *App, env, flag string, state store.State) {
	t.Helper()
	if err := a.store.PutState(withCRBypass(context.Background()), env, flag, state); err != nil {
		t.Fatal(err)
	}
}

func waitForCR(t *testing.T, timeout time.Duration, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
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
	if action == "approve" && body == "" {
		body = `{"revision":"` + createGet(t, srv, id).Revision + `"}`
	}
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

func TestMoveFlagCannotBypassProtection(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/projects/p2", `{"name":"P2"}`)
	put(t, srv, "/api/flags/in", `{"description":"x"}`)
	put(t, srv, "/api/flags/out", `{"description":"x","project":"p2"}`)
	put(t, srv, "/api/flags/fresh", `{"description":"x","project":"p2"}`)
	put(t, srv, "/api/environments/production/flags/out", `{"enabled":false,"default":"changed"}`)
	protect(t, srv, "default", "production", 1)
	if code, body := do(t, srv, http.MethodPut, "/api/flags/in", `{"description":"x","project":"p2"}`); code != http.StatusConflict {
		t.Fatalf("move disabled flag out of protected project: %d %s, want 409", code, body)
	}
	if code, body := do(t, srv, http.MethodPut, "/api/flags/out", `{"description":"x","project":"default"}`); code != http.StatusConflict {
		t.Fatalf("move flag with state into protected project: %d %s, want 409", code, body)
	}
	put(t, srv, "/api/flags/fresh", `{"description":"x","project":"default"}`)
	put(t, srv, "/api/flags/in", `{"description":"renamed"}`)
}

func TestSegmentEditCannotBypassProtection(t *testing.T) {
	a, srv := crSetup(t, 1)
	put(t, srv, "/api/segments/beta", `{"name":"Beta","conditions":[{"attr":"plan","op":"eq","value":"beta"}]}`)
	bypassPut(t, a, "production", "f", store.State{Enabled: true, Default: json.RawMessage("false"), Rules: []eval.Rule{{Segments: []string{"beta"}, Value: json.RawMessage("true")}}})
	if code, body := do(t, srv, http.MethodPut, "/api/segments/beta", `{"name":"Beta","conditions":[{"attr":"plan","op":"neq","value":"none"}]}`); code != http.StatusConflict {
		t.Fatalf("segment edit: %d %s, want 409", code, body)
	}
	put(t, srv, "/api/segments/beta", `{"name":"Beta users","conditions":[{"attr":"plan","op":"eq","value":"beta"}]}`)
	put(t, srv, "/api/segments/other", `{"name":"Other","conditions":[{"attr":"plan","op":"eq","value":"a"}]}`)
	put(t, srv, "/api/segments/other", `{"name":"Other","conditions":[{"attr":"plan","op":"eq","value":"b"}]}`)
}

func TestCRApproveIsBoundToRevision(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-revision@example.test", "editor")
	bob, _ := newUser(t, a, "bob-revision@example.test", "admin")
	cr := createCR(t, srv, alice, crBody("f"))
	crAct(t, srv, alice, cr.ID, "submit", "")
	reviewed := createGet(t, srv, cr.ID)
	path := "/api/change-requests/" + itoa(cr.ID)
	if code, body := doUser(t, srv, alice, http.MethodPut, path, `{"title":"Change f","changes":[{"op":"set_state","flag":"f","payload":{"enabled":true,"default":"other"}}]}`); code != 200 {
		t.Fatalf("edit: %d %s", code, body)
	}
	if code, _ := doUser(t, srv, bob, http.MethodPost, path+"/approve", ""); code != http.StatusBadRequest {
		t.Fatalf("approve without revision: %d, want 400", code)
	}
	if code, _ := doUser(t, srv, bob, http.MethodPost, path+"/approve", `{"revision":"`+reviewed.Revision+`"}`); code != http.StatusConflict {
		t.Fatalf("approve stale revision: %d, want 409", code)
	}
	if code, body := crAct(t, srv, bob, cr.ID, "approve", ""); code != 200 {
		t.Fatalf("approve current revision: %d %s", code, body)
	}
}

func TestCRKeyAuthorNeedsStateWrite(t *testing.T) {
	a, srv := crSetup(t, 1)
	account, err := a.authz.CreateServiceAccount(context.Background(), "reader", "viewer")
	mustNil(t, err)
	_, token, err := a.auth.CreateKey(context.Background(), "reader", auth.KeyAdmin, "", nil, account.ID)
	mustNil(t, err)
	cr := createCR(t, srv, "", crBody("f"))
	path := "/api/change-requests/" + itoa(cr.ID)
	if code, _ := doAs(t, srv, token, http.MethodPut, path, `{"title":"x","changes":[{"op":"clear_state","flag":"f"}]}`); code != http.StatusForbidden {
		t.Errorf("edit: %d, want 403", code)
	}
	for _, action := range []string{"submit", "cancel"} {
		if code, _ := doAs(t, srv, token, http.MethodPost, path+"/"+action, ""); code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", action, code)
		}
	}
}

func TestCRApplyRechecksRequiredApprovals(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-recheck@example.test", "editor")
	bob, _ := newUser(t, a, "bob-recheck@example.test", "admin")
	cr := approved(t, srv, alice, bob, crBody("f"))
	scheduled := approved(t, srv, alice, bob, crBody("f"))
	due := time.Now().Add(time.Hour)
	if code, body := crAct(t, srv, alice, scheduled.ID, "schedule", `{"scheduled_at":"`+due.UTC().Format(time.RFC3339)+`"}`); code != 200 {
		t.Fatalf("schedule: %d %s", code, body)
	}
	protect(t, srv, "default", "production", 3)
	if code, _ := crAct(t, srv, alice, cr.ID, "apply", ""); code != http.StatusConflict {
		t.Fatalf("apply under a stricter policy: %d, want 409", code)
	}
	makeDue(t, a)
	waitForCR(t, 5*time.Second, func() bool { return createGet(t, srv, scheduled.ID).State == "failed" })
	if stateOf(t, a, "production", "f").Enabled {
		t.Fatal("applied without enough approvals")
	}
}

func TestVersionsStayMonotonicAfterClear(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-aba@example.test", "editor")
	bob, _ := newUser(t, a, "bob-aba@example.test", "admin")
	on := store.State{Enabled: true, Default: json.RawMessage("true")}
	bypassPut(t, a, "production", "f", on)
	cr := approved(t, srv, alice, bob, crBody("f"))
	mustNil(t, a.store.ClearState(withCRBypass(context.Background()), "production", "f"))
	bypassPut(t, a, "production", "f", on)
	if got := stateOf(t, a, "production", "f").Version; got != 2 {
		t.Fatalf("version after recreate = %d, want 2", got)
	}
	if code, _ := crAct(t, srv, alice, cr.ID, "apply", ""); code != http.StatusConflict {
		t.Fatalf("apply over a recreated state: %d, want 409", code)
	}
}

func TestCRCancelAfterFailedJob(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-stuck@example.test", "editor")
	bob, _ := newUser(t, a, "bob-stuck@example.test", "admin")
	cr := approved(t, srv, alice, bob, crBody("f"))
	due := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if code, body := crAct(t, srv, alice, cr.ID, "schedule", `{"scheduled_at":"`+due+`"}`); code != 200 {
		t.Fatalf("schedule: %d %s", code, body)
	}
	_, err := a.db.Exec(`UPDATE jobs SET state='failed'`)
	mustNil(t, err)
	if code, body := crAct(t, srv, alice, cr.ID, "cancel", ""); code != 200 {
		t.Fatalf("cancel after failed job: %d %s", code, body)
	}
}

func TestWithTxRollsBackOnPanic(t *testing.T) {
	a, srv := newTestApp(t)
	func() {
		defer func() { recover() }()
		a.withTx(context.Background(), func(*sql.Tx) error { panic("boom") })
	}()
	put(t, srv, "/api/flags/after", `{"description":"x"}`)
}

func TestCRApplyFailsWhenFlagMovedProject(t *testing.T) {
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-moved-cr@example.test", "editor")
	bob, _ := newUser(t, a, "bob-moved-cr@example.test", "admin")
	cr := approved(t, srv, alice, bob, crBody("f"))
	put(t, srv, "/api/projects/p2", `{"name":"P2"}`)
	put(t, srv, "/api/projects/default/environments/production/change-requests", `{"enabled":false,"required_approvals":1}`)
	put(t, srv, "/api/flags/f", `{"description":"x","project":"p2"}`)
	if code, body := crAct(t, srv, alice, cr.ID, "apply", ""); code != http.StatusConflict {
		t.Fatalf("apply after move: %d %s, want 409", code, body)
	}
	if got := createGet(t, srv, cr.ID); got.State != "failed" || !strings.Contains(got.Error, "moved to another project") || strings.Contains(got.Error, "p2") {
		t.Fatalf("change request after move: %+v", got)
	}
	if stateOf(t, a, "production", "f").Enabled {
		t.Fatal("change request approved in default changed a flag in p2")
	}
}

func TestSegmentEditAfterApprovalStopsApply(t *testing.T) {
	segment := func(value string) string {
		return `{"name":"Beta","conditions":[{"attr":"plan","op":"eq","value":"` + value + `"}]}`
	}
	a, srv := crSetup(t, 1)
	alice, _ := newUser(t, a, "alice-segment@example.test", "editor")
	bob, _ := newUser(t, a, "bob-segment@example.test", "admin")
	body := `{"title":"Target beta","changes":[{"op":"set_state","flag":"f","payload":{"enabled":true,"default":false,"rules":[{"segments":["beta"],"value":true}]}}]}`
	path := func(cr ChangeRequest) string { return "/api/change-requests/" + itoa(cr.ID) }
	put(t, srv, "/api/segments/beta", segment("beta"))

	create := strings.Replace(body, `{"title"`, `{"project":"default","env":"production","title"`, 1)
	cr := createCR(t, srv, alice, create)
	crAct(t, srv, alice, cr.ID, "submit", "")
	reviewed := createGet(t, srv, cr.ID)
	put(t, srv, "/api/segments/beta", segment("free"))
	if code, out := crAct(t, srv, bob, cr.ID, "approve", ""); code != http.StatusConflict {
		t.Fatalf("approve with a changed segment: %d %s, want 409", code, out)
	}
	if code, out := doUser(t, srv, alice, http.MethodPut, path(cr), body); code != 200 {
		t.Fatalf("edit: %d %s", code, out)
	}
	if createGet(t, srv, cr.ID).Revision == reviewed.Revision {
		t.Fatal("revision does not cover the segment")
	}
	if code, out := crAct(t, srv, bob, cr.ID, "approve", ""); code != 200 {
		t.Fatalf("approve: %d %s", code, out)
	}
	put(t, srv, "/api/segments/beta", segment("everyone"))
	if code, out := crAct(t, srv, alice, cr.ID, "schedule", `{"scheduled_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`); code != http.StatusConflict {
		t.Fatalf("schedule with a changed segment: %d %s, want 409", code, out)
	}
	if code, out := crAct(t, srv, alice, cr.ID, "apply", ""); code != http.StatusConflict {
		t.Fatalf("apply with a changed segment: %d %s, want 409", code, out)
	}
	if got := createGet(t, srv, cr.ID); got.State != "conflict" {
		t.Fatalf("state = %s, want conflict", got.State)
	}
	if f, _ := a.store.Get("production", "f"); f.Enabled {
		t.Fatal("unapproved targeting was applied")
	}

	again := createCR(t, srv, alice, create)
	crAct(t, srv, alice, again.ID, "submit", "")
	crAct(t, srv, bob, again.ID, "approve", "")
	put(t, srv, "/api/segments/beta", `{"name":"Renamed","conditions":[{"attr":"plan","op":"eq","value":"everyone"}]}`)
	if code, out := crAct(t, srv, alice, again.ID, "apply", ""); code != 200 {
		t.Fatalf("apply after a rename: %d %s", code, out)
	}
}

func TestRecreateCannotBypassProtection(t *testing.T) {
	a, srv := newTestApp(t)
	alice, _ := newUser(t, a, "alice-recreate@example.test", "editor")
	put(t, srv, "/api/projects/p2", `{"name":"P2"}`)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	put(t, srv, "/api/flags/valued", `{"description":"x"}`)
	put(t, srv, "/api/flags/free", `{"description":"x","project":"p2"}`)
	put(t, srv, "/api/environments/production/flags/valued", `{"enabled":false,"default":"blue"}`)
	protect(t, srv, "default", "production", 1)
	if code, body := doUser(t, srv, alice, http.MethodDelete, "/api/flags/valued", ""); code != http.StatusConflict {
		t.Fatalf("delete a disabled flag that serves a value: %d %s, want 409", code, body)
	}
	if code, body := doUser(t, srv, alice, http.MethodDelete, "/api/flags/f", ""); code/100 != 2 {
		t.Fatalf("delete: %d %s", code, body)
	}
	if code, body := doUser(t, srv, alice, http.MethodPut, "/api/flags/f", `{"description":"x","project":"p2"}`); code != http.StatusConflict {
		t.Fatalf("recreate in an unprotected project: %d %s, want 409", code, body)
	}
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	if code, _ := do(t, srv, http.MethodDelete, "/api/flags/free", ""); code/100 != 2 {
		t.Fatalf("delete free flag: %d", code)
	}
	put(t, srv, "/api/flags/free", `{"description":"x","project":"default"}`)
}

func TestDeleteProjectWithChangeRequests(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/projects/p", `{"name":"P"}`)
	put(t, srv, "/api/flags/pf", `{"description":"x","project":"p"}`)
	protect(t, srv, "p", "production", 1)
	cr := createCR(t, srv, "", strings.Replace(crBody("pf"), `"project":"default"`, `"project":"p"`, 1))
	do(t, srv, http.MethodDelete, "/api/flags/pf", "")
	if code, body := do(t, srv, http.MethodDelete, "/api/projects/p", ""); code != http.StatusConflict {
		t.Fatalf("delete with an open request: %d %s, want 409", code, body)
	}
	unprotect(t, srv, "p", "production")
	put(t, srv, "/api/environments/qa", `{"name":"QA"}`)
	if code, body := do(t, srv, http.MethodDelete, "/api/environments/production", ""); code != http.StatusConflict {
		t.Fatalf("delete env with an open request: %d %s, want 409", code, body)
	}
	crAct(t, srv, "", cr.ID, "cancel", "")
	if code, body := do(t, srv, http.MethodDelete, "/api/projects/p", ""); code/100 != 2 {
		t.Fatalf("delete: %d %s", code, body)
	}
	put(t, srv, "/api/projects/p", `{"name":"P again"}`)
	if code, _ := do(t, srv, http.MethodGet, "/api/change-requests/"+itoa(cr.ID), ""); code != http.StatusNotFound {
		t.Fatalf("old request in the new project: %d, want 404", code)
	}
}

func unprotect(t *testing.T, srv *httptest.Server, project, env string) {
	t.Helper()
	put(t, srv, "/api/projects/"+project+"/environments/"+env+"/change-requests", `{"enabled":false,"required_approvals":1}`)
}
