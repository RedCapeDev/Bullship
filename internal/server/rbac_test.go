package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/auth"
	"github.com/redcapedev/bullship/internal/store"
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

func TestUpdateServiceAccount(t *testing.T) {
	a, srv := newTestApp(t)
	key, id := serviceAccountKey(t, a, "viewer")
	serviceAccountKey(t, a, "editor")
	viewer, _ := sessionToken(t, a, "viewer")
	path := fmt.Sprintf("/api/service-accounts/%d", id)
	if code, _ := doSession(t, srv, viewer, "PUT", path, `{"name":"x"}`); code != 403 {
		t.Errorf("update as a viewer = %d", code)
	}
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{path, `{"root_role":"nope"}`, 400},
		{path, `{"name":""}`, 400},
		{path, `{"name":"SA-editor"}`, 409},
		{"/api/service-accounts/999", `{"name":"x"}`, 404},
		{"/api/service-accounts/x", `{"name":"x"}`, 400},
		{path, `{"name":"SA-viewer"}`, 200},
	} {
		if code, body := do(t, srv, "PUT", tc.path, tc.body); code != tc.want {
			t.Errorf("PUT %s %s: %d %s, want %d", tc.path, tc.body, code, body, tc.want)
		}
	}
	if code, _ := doAs(t, srv, key, "PUT", "/api/flags/new", `{}`); code != 403 {
		t.Errorf("create a flag as a viewer account = %d", code)
	}
	if code, body := do(t, srv, "PUT", path, `{"root_role":"editor"}`); code != 200 || !strings.Contains(body, `"name":"SA-viewer","root_role":"editor"`) {
		t.Errorf("change the root role: %d %s", code, body)
	}
	if code, body := doAs(t, srv, key, "PUT", "/api/flags/new", `{}`); code != 200 {
		t.Errorf("create a flag as an editor account: %d %s", code, body)
	}
	if _, body := do(t, srv, "GET", "/api/events?type=service_account.updated", ""); !strings.Contains(body, `"root_role":"viewer"`) || !strings.Contains(body, `"root_role":"editor"`) {
		t.Errorf("audit event without before and after: %s", body)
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

func wantCodes(t *testing.T, srv *httptest.Server, session string, calls []struct {
	name, method, path, body string
	want                     int
}) {
	t.Helper()
	for _, c := range calls {
		if code, body := doSession(t, srv, session, c.method, c.path, c.body); code != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, code, body, c.want)
		}
	}
}

func TestNobodyGrantsMoreThanTheyHold(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	put(t, srv, "/api/projects/hidden", `{"visibility":"private"}`)
	put(t, srv, "/api/roles/delegate", `{"name":"Delegate","type":"root","grants":[{"perm":"user.manage"},{"perm":"apikey.manage"},{"perm":"flag.update"},{"perm":"state.write","envs":["staging"]}]}`)
	put(t, srv, "/api/roles/flag-editor", `{"name":"Flag editor","type":"project","grants":[{"perm":"flag.update"}]}`)
	put(t, srv, "/api/roles/flag-remover", `{"name":"Flag remover","type":"project","grants":[{"perm":"flag.delete"}]}`)

	delegate, delegateID := sessionToken(t, a, "delegate")
	_, adminID := sessionToken(t, a, "admin")
	_, editorID := sessionToken(t, a, "editor")
	_, viewerID := sessionToken(t, a, "viewer")
	member, err := a.authz.CreateUser(t.Context(), "member@example.test", "Member", "correct horse", "viewer")
	mustNil(t, err)
	off, err := a.authz.CreateUser(t.Context(), "off@example.test", "Off", "correct horse", "editor")
	mustNil(t, err)
	disabled := true
	_, err = a.authz.UpdateUser(t.Context(), off.ID, auth.UserUpdate{Disabled: &disabled})
	mustNil(t, err)
	_, adminSA := serviceAccountKey(t, a, "admin")
	_, viewerSA := serviceAccountKey(t, a, "viewer")
	_, delegateSA := serviceAccountKey(t, a, "delegate")

	put(t, srv, "/api/groups/plain", `{"name":"Plain","members":[]}`)
	put(t, srv, "/api/groups/removers", `{"name":"Removers","members":[]}`)
	put(t, srv, "/api/groups/hidden-team", fmt.Sprintf(`{"name":"Hidden team","members":[%d]}`, member.ID))
	put(t, srv, "/api/projects/default/access", fmt.Sprintf(`[{"principal_type":"group","principal_id":"removers","role":"flag-remover"},
		{"principal_type":"service_account","principal_id":"%d","role":"flag-remover"}]`, viewerSA))
	put(t, srv, "/api/projects/hidden/access", `[{"principal_type":"group","principal_id":"hidden-team","role":"flag-editor"}]`)

	user := func(id int64) string { return fmt.Sprintf("/api/users/%d", id) }
	keys := func(id int64) string { return fmt.Sprintf("/api/service-accounts/%d/keys", id) }
	wantCodes(t, srv, delegate, []struct {
		name, method, path, body string
		want                     int
	}{
		{"admin key", "POST", "/api/api-keys", `{"name":"k","type":"admin"}`, 403},
		{"key for all projects", "POST", "/api/api-keys", `{"name":"k","type":"server","env":"production"}`, 403},
		{"key for a hidden project", "POST", "/api/api-keys", `{"name":"k","type":"server","env":"production","projects":["default","hidden"]}`, 404},
		{"key for a visible project", "POST", "/api/api-keys", `{"name":"k","type":"server","env":"production","projects":["default"]}`, 200},

		{"create an admin", "POST", "/api/users", `{"email":"a@example.test","root_role":"admin"}`, 403},
		{"create an editor", "POST", "/api/users", `{"email":"a@example.test","root_role":"editor"}`, 403},
		{"create a viewer", "POST", "/api/users", `{"email":"a@example.test","root_role":"viewer"}`, 200},
		{"create an equal", "POST", "/api/users", `{"email":"b@example.test","root_role":"delegate"}`, 200},
		{"promote itself", "PUT", user(delegateID), `{"root_role":"admin"}`, 403},
		{"password of an admin", "PUT", user(adminID), `{"password":"battery staple"}`, 403},
		{"password of a hidden project member", "PUT", user(member.ID), `{"password":"battery staple"}`, 403},
		{"password of a viewer", "PUT", user(viewerID), `{"password":"battery staple"}`, 200},
		{"enable an editor", "PUT", user(off.ID), `{"disabled":false}`, 403},
		{"rename an editor with the same role", "PUT", user(editorID), `{"name":"Ed","root_role":"editor"}`, 200},
		{"disable an editor", "PUT", user(editorID), `{"disabled":true}`, 200},

		{"admin service account", "POST", "/api/service-accounts", `{"name":"x","root_role":"admin"}`, 403},
		{"viewer service account", "POST", "/api/service-accounts", `{"name":"x","root_role":"viewer"}`, 200},
		{"promote a service account", "PUT", fmt.Sprintf("/api/service-accounts/%d", viewerSA), `{"root_role":"admin"}`, 403},
		{"rename a stronger service account", "PUT", fmt.Sprintf("/api/service-accounts/%d", adminSA), `{"name":"renamed","root_role":"admin"}`, 200},
		{"key of an admin service account", "POST", keys(adminSA), `{"name":"k"}`, 403},
		{"key of a service account with a stronger project role", "POST", keys(viewerSA), `{"name":"k"}`, 403},
		{"key of an equal service account", "POST", keys(delegateSA), `{"name":"k"}`, 200},
		{"key of an unknown service account", "POST", keys(999), `{"name":"k"}`, 404},

		{"widen its own role", "PUT", "/api/roles/delegate", `{"name":"D","type":"root","grants":[{"perm":"user.manage"},{"perm":"audit.read"}]}`, 403},
		{"widen the environments of its own role", "PUT", "/api/roles/delegate", `{"name":"D","type":"root","grants":[{"perm":"state.write"}]}`, 403},
		{"new role with a permission it lacks", "PUT", "/api/roles/strong", `{"name":"S","type":"project","grants":[{"perm":"flag.delete"}]}`, 403},
		{"new role with an environment it lacks", "PUT", "/api/roles/strong", `{"name":"S","type":"root","grants":[{"perm":"state.write","envs":["staging","production"]}]}`, 403},
		{"new role within its rights", "PUT", "/api/roles/weak", `{"name":"W","type":"root","grants":[{"perm":"flag.update"},{"perm":"state.write","envs":["staging"]}]}`, 200},
		{"rename a stronger role", "PUT", "/api/roles/flag-remover", `{"name":"Renamed","type":"project","grants":[{"perm":"flag.delete"}]}`, 200},
		{"widen a role used in a hidden project", "PUT", "/api/roles/flag-editor", `{"name":"F","type":"project","grants":[{"perm":"flag.update"},{"perm":"state.write","envs":["staging"]}]}`, 403},

		{"join a stronger group", "PUT", "/api/groups/removers", fmt.Sprintf(`{"name":"R","members":[%d]}`, delegateID), 403},
		{"claim for a stronger group", "PUT", "/api/groups/removers", `{"name":"R","oidc_claim_value":"everyone"}`, 403},
		{"join a hidden project group", "PUT", "/api/groups/hidden-team", fmt.Sprintf(`{"name":"H","members":[%d,%d]}`, member.ID, delegateID), 403},
		{"empty a hidden project group", "PUT", "/api/groups/hidden-team", `{"name":"H","members":[]}`, 200},
		{"join a group without access", "PUT", "/api/groups/plain", fmt.Sprintf(`{"name":"P","oidc_claim_value":"all","members":[%d]}`, delegateID), 200},

		{"default role admin", "PUT", "/api/settings/default_root_role", `"admin"`, 403},
		{"default role viewer", "PUT", "/api/settings/default_root_role", `"viewer"`, 200},
		{"own password", "PUT", user(delegateID), `{"password":"battery staple"}`, 200},
	})
}

func TestProjectManagerGrantsOnlyItsOwnRights(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/projects/shop", `{"visibility":"private"}`)
	put(t, srv, "/api/roles/owner", `{"name":"Owner","type":"project","grants":[{"perm":"project.manage"},{"perm":"flag.update"}]}`)
	put(t, srv, "/api/roles/flag-editor", `{"name":"Flag editor","type":"project","grants":[{"perm":"flag.update"}]}`)
	put(t, srv, "/api/roles/flag-remover", `{"name":"Flag remover","type":"project","grants":[{"perm":"flag.delete"}]}`)
	owner, ownerID := sessionToken(t, a, "editor")
	_, otherID := sessionToken(t, a, "viewer")
	entry := func(id int64, role string) string {
		return fmt.Sprintf(`{"principal_type":"user","principal_id":"%d","role":"%s"}`, id, role)
	}
	own, existing := entry(ownerID, "owner"), entry(otherID, "flag-remover")
	put(t, srv, "/api/projects/shop/access", "["+own+","+existing+"]")

	wantCodes(t, srv, owner, []struct {
		name, method, path, body string
		want                     int
	}{
		{"give itself a stronger role", "PUT", "/api/projects/shop/access", "[" + own + "," + existing + "," + entry(ownerID, "flag-remover") + "]", 403},
		{"keep a stronger assignment and add a weaker one", "PUT", "/api/projects/shop/access", "[" + own + "," + existing + "," + entry(otherID, "flag-editor") + "]", 200},
		{"remove assignments", "PUT", "/api/projects/shop/access", "[" + own + "]", 200},
		{"open the project to root roles", "PUT", "/api/projects/shop", `{"visibility":"open"}`, 403},
		{"rename the project", "PUT", "/api/projects/shop", `{"name":"Shop"}`, 200},
		{"protect the project", "PUT", "/api/projects/shop", `{"visibility":"protected"}`, 200},
	})

	put(t, srv, "/api/roles/owner", `{"name":"Owner","type":"project","grants":[{"perm":"project.manage"},{"perm":"flag.create"},{"perm":"flag.update"},{"perm":"flag.delete"},{"perm":"state.write"},{"perm":"segment.manage"}]}`)
	if code, body := doSession(t, srv, owner, "PUT", "/api/projects/shop", `{"visibility":"open"}`); code != 200 {
		t.Errorf("open the project with all rights of the root roles: %d %s", code, body)
	}
}

func TestMovedFlagGivesNoNewRights(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/environments/staging", `{"name":"Staging"}`)
	roles := map[string]string{
		"updater":  `{"perm":"flag.update"}`,
		"writer":   `{"perm":"flag.update"},{"perm":"state.write"}`,
		"remover":  `{"perm":"flag.update"},{"perm":"flag.delete"}`,
		"staging":  `{"perm":"flag.update"},{"perm":"flag.delete"},{"perm":"state.write","envs":["staging"]}`,
		"complete": `{"perm":"flag.update"},{"perm":"flag.delete"},{"perm":"state.write"}`,
		"target":   `{"perm":"flag.create"},{"perm":"state.write"}`,
	}
	for key, grants := range roles {
		put(t, srv, "/api/roles/"+key, fmt.Sprintf(`{"name":"R","type":"project","grants":[%s]}`, grants))
	}
	put(t, srv, "/api/projects/source", `{"visibility":"protected"}`)
	put(t, srv, "/api/projects/target", `{"visibility":"protected"}`)
	put(t, srv, "/api/projects/open", `{}`)
	viewer, viewerID := sessionToken(t, a, "viewer")
	editor, _ := sessionToken(t, a, "editor")
	serverKey := mkKey(t, srv, `{"name":"app","type":"server","env":"production"}`)
	assign := func(t *testing.T, project, role string) {
		t.Helper()
		put(t, srv, "/api/projects/"+project+"/access", fmt.Sprintf(`[{"principal_type":"user","principal_id":"%d","role":"%s"}]`, viewerID, role))
	}
	assign(t, "target", "target")

	for _, tc := range []struct {
		role string
		want int
	}{{"updater", 403}, {"writer", 403}, {"remover", 403}, {"staging", 403}, {"complete", 200}} {
		t.Run("move as "+tc.role, func(t *testing.T) {
			flag := "/api/flags/move-" + tc.role
			put(t, srv, flag, `{"project":"source"}`)
			assign(t, "source", tc.role)
			if code, body := doSession(t, srv, viewer, "PUT", flag, `{"project":"target"}`); code != tc.want {
				t.Errorf("move: %d %s, want %d", code, body, tc.want)
			}
			doSession(t, srv, viewer, "PUT", "/api/environments/production/flags/move-"+tc.role, `{"default":"taken"}`)
			_, value := doAs(t, srv, serverKey, "POST", "/api/environments/production/evaluate/move-"+tc.role, `{}`)
			if tc.want == 403 && strings.Contains(value, "taken") && tc.role != "writer" {
				t.Errorf("served value changed: %s", value)
			}
		})
	}

	for _, tc := range []struct {
		role string
		want int
	}{{"remover", 403}, {"staging", 403}, {"complete", 200}} {
		t.Run("delete and create again as "+tc.role, func(t *testing.T) {
			flag := "/api/flags/again-" + tc.role
			put(t, srv, flag, `{"project":"source"}`)
			assign(t, "source", tc.role)
			if code, body := doSession(t, srv, viewer, "DELETE", flag, ""); code != 200 {
				t.Fatalf("delete: %d %s", code, body)
			}
			if code, body := doSession(t, srv, viewer, "PUT", flag, `{"project":"target"}`); code != tc.want {
				t.Errorf("create: %d %s, want %d", code, body, tc.want)
			}
			if code, body := do(t, srv, "PUT", flag, `{"project":"target"}`); code != 200 {
				t.Errorf("create as admin: %d %s", code, body)
			}
		})
	}

	t.Run("editor between open projects", func(t *testing.T) {
		put(t, srv, "/api/flags/free", `{}`)
		if code, body := doSession(t, srv, editor, "PUT", "/api/flags/free", `{"project":"open"}`); code != 200 {
			t.Errorf("move: %d %s", code, body)
		}
		if code, body := doSession(t, srv, editor, "DELETE", "/api/flags/free", ""); code != 200 {
			t.Fatalf("delete: %d %s", code, body)
		}
		if code, body := doSession(t, srv, editor, "PUT", "/api/flags/free", `{}`); code != 200 {
			t.Errorf("create again: %d %s", code, body)
		}
	})

	t.Run("key of a deleted project", func(t *testing.T) {
		put(t, srv, "/api/projects/gone", `{"visibility":"private"}`)
		put(t, srv, "/api/flags/orphan", `{"project":"gone"}`)
		for _, path := range []string{"/api/flags/orphan", "/api/projects/gone"} {
			if code, body := do(t, srv, "DELETE", path, ""); code != 200 {
				t.Fatalf("DELETE %s: %d %s", path, code, body)
			}
		}
		if code, body := doSession(t, srv, viewer, "PUT", "/api/flags/orphan", `{"project":"target"}`); code != 200 {
			t.Errorf("create: %d %s", code, body)
		}
	})
}

func TestFlagKeyHidesPrivateProject(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/projects/hidden", `{"visibility":"private"}`)
	put(t, srv, "/api/flags/live", `{"project":"hidden"}`)
	put(t, srv, "/api/flags/deleted", `{"project":"hidden"}`)
	if code, body := do(t, srv, "DELETE", "/api/flags/deleted", ""); code != 200 {
		t.Fatalf("delete: %d %s", code, body)
	}
	editor, _ := sessionToken(t, a, "editor")
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"PUT", "/api/flags/live", 404},
		{"DELETE", "/api/flags/live", 404},
		{"PUT", "/api/environments/production/flags/live", 404},
		{"PUT", "/api/flags/deleted", 409},
	} {
		code, body := doSession(t, srv, editor, tc.method, tc.path, `{}`)
		if code != tc.want || strings.Contains(body, "hidden") {
			t.Errorf("%s %s: %d %s, want %d without the project", tc.method, tc.path, code, body, tc.want)
		}
	}
}

func TestStateWriteChecksRightsAfterTheBody(t *testing.T) {
	a, srv := newTestApp(t)
	viewer, _ := sessionToken(t, a, "viewer")
	body, send := io.Pipe()
	req, err := http.NewRequest("PUT", srv.URL+"/api/environments/production/flags/late", body)
	mustNil(t, err)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: viewer})
	done := make(chan int, 1)
	go func() {
		res, err := srv.Client().Do(req)
		if err != nil {
			done <- 0
			return
		}
		res.Body.Close()
		done <- res.StatusCode
	}()
	_, err = send.Write([]byte(`{"default":`))
	mustNil(t, err)
	time.Sleep(100 * time.Millisecond)
	put(t, srv, "/api/flags/late", `{}`)
	_, err = send.Write([]byte(`"taken"}`))
	mustNil(t, err)
	mustNil(t, send.Close())
	if code := <-done; code != 403 {
		t.Errorf("late write = %d, want 403", code)
	}
	if st, _ := a.store.StateOf("production", "late"); st.Version != 0 {
		t.Errorf("a viewer wrote the state: %s", st.Default)
	}
}

func TestDeleteAndSegmentWritesCheckRightsAtTheWrite(t *testing.T) {
	a, srv := newTestApp(t)
	viewer, _ := sessionToken(t, a, "viewer")
	for _, tc := range []struct{ method, path, body string }{
		{"DELETE", "/api/flags/late", ""},
		{"DELETE", "/api/segments/late", ""},
	} {
		done := make(chan int, 1)
		mustNil(t, a.withTx(t.Context(), func(tx *sql.Tx) error {
			go func() {
				code, _ := doSession(t, srv, viewer, tc.method, tc.path, tc.body)
				done <- code
			}()
			time.Sleep(100 * time.Millisecond)
			if err := a.store.PutFlagTx(t.Context(), tx, store.FlagDef{Key: "late"}); err != nil {
				return err
			}
			return a.store.PutSegmentTx(t.Context(), tx, store.SegmentDef{Key: "late", Conditions: []eval.Condition{{Attr: "plan", Op: "eq", Value: "pro"}}})
		}))
		if code := <-done; code != 409 {
			t.Errorf("%s %s = %d, want 409", tc.method, tc.path, code)
		}
		_, flag := a.store.FlagProject("late")
		if !flag || len(a.store.Segments()) != 1 {
			t.Errorf("%s %s: a viewer deleted it", tc.method, tc.path)
			return
		}
		mustNil(t, a.store.DeleteFlag(t.Context(), "late"))
		mustNil(t, a.store.DeleteSegment(t.Context(), "late"))
	}
}
