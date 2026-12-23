package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/internal/auth"
)

func doSession(t *testing.T, srv *httptest.Server, token, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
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

func sessionToken(t *testing.T, a *App, role string) (string, int64) {
	t.Helper()
	u, err := a.authz.CreateUser(context.Background(), fmt.Sprintf("%s@example.test", role), role, "correct horse", role)
	if err != nil {
		t.Fatal(err)
	}
	token, err := a.authz.CreateSession(context.Background(), u.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return token, u.ID
}

func TestRBACRoleAndGroupRoutes(t *testing.T) {
	a, srv := newTestApp(t)
	if code, body := do(t, srv, "GET", "/api/roles", ""); code != 200 || !strings.Contains(body, `"key":"viewer"`) {
		t.Fatalf("list roles: %d %s", code, body)
	}
	if code, body := do(t, srv, "PUT", "/api/roles/qa", `{"name":"QA","type":"project","grants":[{"perm":"flag.update"}]}`); code != 200 {
		t.Fatalf("create role: %d %s", code, body)
	}
	if code, _ := do(t, srv, "PUT", "/api/roles/admin", `{"name":"x","type":"root"}`); code != 409 {
		t.Fatalf("edit builtin = %d", code)
	}
	if code, _ := do(t, srv, "PUT", "/api/roles/Bad", `{"name":"x","type":"root"}`); code != 400 {
		t.Fatalf("invalid role key = %d", code)
	}
	if code, _ := do(t, srv, "DELETE", "/api/roles/Bad", ""); code != 400 {
		t.Fatalf("invalid role delete key = %d", code)
	}
	u, err := a.authz.CreateUser(context.Background(), "member@example.test", "Member", "correct horse", "viewer")
	if err != nil {
		t.Fatal(err)
	}
	group := fmt.Sprintf(`{"name":"Engineering","oidc_claim_value":"engineering","members":[%d]}`, u.ID)
	if code, body := do(t, srv, "PUT", "/api/groups/engineering", group); code != 200 {
		t.Fatalf("put group: %d %s", code, body)
	}
	if code, body := do(t, srv, "PUT", "/api/groups/invalid", `{"name":"Invalid","members":[999]}`); code != 400 {
		t.Fatalf("invalid member: %d %s", code, body)
	}
	if code, _ := do(t, srv, "DELETE", "/api/groups/Bad", ""); code != 400 {
		t.Fatalf("invalid group delete key = %d", code)
	}
}

func TestRBACProjectAccessAndVisibility(t *testing.T) {
	a, srv := newTestApp(t)
	viewerToken, userID := sessionToken(t, a, "viewer")
	put(t, srv, "/api/projects/private", `{"name":"Private","visibility":"private"}`)
	if code, _ := do(t, srv, "PUT", "/api/projects/private", `{"name":"Private","visibility":"hidden"}`); code != 400 {
		t.Fatalf("invalid visibility = %d", code)
	}
	put(t, srv, "/api/flags/secret", `{"description":"secret","project":"private"}`)

	if code, _ := doSession(t, srv, viewerToken, "GET", "/api/flags?project=private", ""); code != 404 {
		t.Fatalf("private project flags = %d", code)
	}
	if code, _ := doSession(t, srv, viewerToken, "PUT", "/api/flags/secret", `{"description":"changed","project":"private"}`); code != 404 {
		t.Fatalf("private project flag update = %d", code)
	}
	if _, body := doSession(t, srv, viewerToken, "GET", "/api/projects", ""); strings.Contains(body, "private") {
		t.Fatalf("private project leaked: %s", body)
	}
	put(t, srv, "/api/roles/qa", `{"name":"QA","type":"project","grants":[{"perm":"flag.update"}]}`)
	put(t, srv, "/api/projects/private/access", fmt.Sprintf(`[{"principal_type":"user","principal_id":"%d","role":"qa"}]`, userID))
	if code, body := doSession(t, srv, viewerToken, "GET", "/api/flags?project=private", ""); code != 200 || !strings.Contains(body, "secret") {
		t.Fatalf("member read: %d %s", code, body)
	}
	if code, body := doSession(t, srv, viewerToken, "GET", "/api/projects/private/access", ""); code != 200 || !strings.Contains(body, `"role":"qa"`) {
		t.Fatalf("member access read: %d %s", code, body)
	}
	if code, _ := doSession(t, srv, viewerToken, "PUT", "/api/flags/secret", `{"description":"changed","project":"private"}`); code != 200 {
		t.Fatalf("member update: %d", code)
	}
	if code, _ := do(t, srv, "PUT", "/api/projects/private", `{"name":"renamed"}`); code != 200 {
		t.Fatalf("partial update: %d", code)
	}
	if _, body := do(t, srv, "GET", "/api/projects", ""); !strings.Contains(body, `"visibility":"private"`) {
		t.Fatalf("visibility not preserved: %s", body)
	}
}

func TestRBACRoutePermissions(t *testing.T) {
	a, srv := newTestApp(t)
	if code, body := do(t, srv, "POST", "/api/users", `{"email":"new@example.test","name":"New","password":"correct horse","root_role":"editor"}`); code != 200 || !strings.Contains(body, `"root_role":"editor"`) {
		t.Fatalf("create user with root role: %d %s", code, body)
	}
	if code, body := do(t, srv, "POST", "/api/service-accounts", `{"name":"worker","root_role":"viewer"}`); code != 200 || !strings.Contains(body, `"root_role":"viewer"`) {
		t.Fatalf("create service account with root role: %d %s", code, body)
	}
	viewer, _ := sessionToken(t, a, "viewer")
	if code, _ := doSession(t, srv, viewer, "PUT", "/api/environments/staging", `{"name":"Staging"}`); code != 403 {
		t.Fatalf("viewer env write = %d", code)
	}
	if code, _ := doSession(t, srv, viewer, "GET", "/api/api-keys", ""); code != 403 {
		t.Fatalf("viewer key list = %d", code)
	}
	if code, _ := doSession(t, srv, viewer, "GET", "/api/projects", ""); code != 200 {
		t.Fatalf("viewer project read = %d", code)
	}
	custom := auth.Role{Key: "env-admin", Name: "Environment Admin", Type: "root", Grants: []auth.Grant{{Perm: auth.PermEnvManage}}}
	if err := a.authz.PutRole(context.Background(), custom); err != nil {
		t.Fatal(err)
	}
	envToken, _ := sessionToken(t, a, custom.Key)
	if code, _ := doSession(t, srv, envToken, "PUT", "/api/environments/staging", `{"name":"Staging"}`); code != 200 {
		t.Fatalf("custom permission = %d", code)
	}
}

func TestRBACGroupOIDCClaimSync(t *testing.T) {
	a, _ := newTestApp(t)
	u, err := a.authz.CreateUser(context.Background(), "oidc@example.test", "OIDC", "correct horse", "viewer")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.authz.PutGroup(context.Background(), auth.Group{Key: "engineering", Name: "Engineering", OIDCClaimValue: "eng"}); err != nil {
		t.Fatal(err)
	}
	claims := map[string]any{"groups": []any{"eng"}}
	values := auth.GroupsFromClaims(claims, "groups")
	if err := a.authz.SyncOIDCGroups(context.Background(), u.ID, values); err != nil {
		t.Fatal(err)
	}
	members := a.authz.Groups()[0].Members
	if len(members) != 1 || members[0] != u.ID {
		t.Fatalf("OIDC memberships = %v", members)
	}
}

func TestAssignmentWireFormat(t *testing.T) {
	var assignments []auth.Assignment
	if err := json.Unmarshal([]byte(`[{"project":"ignored","principal_type":"user","principal_id":"2","role":"qa"}]`), &assignments); err != nil {
		t.Fatal(err)
	}
	if len(assignments) != 1 || assignments[0].Project != "ignored" || assignments[0].PrincipalID != "2" {
		t.Fatalf("assignment decode = %+v", assignments)
	}
}
