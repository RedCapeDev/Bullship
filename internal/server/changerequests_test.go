package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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
