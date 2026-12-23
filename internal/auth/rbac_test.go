package auth

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bullship-industries/bullship/internal/database"
	"github.com/bullship-industries/bullship/internal/store"
)

func TestBuiltinAndCustomRoles(t *testing.T) {
	z := newTestAuthz(t)
	roles := z.Roles()
	if len(roles) != 3 || roles[0].Key != rootAdmin || roles[1].Key != rootEditor || roles[2].Key != rootViewer {
		t.Fatalf("seeded roles = %+v", roles)
	}
	if len(roles[0].Grants) != len(allPermissions) {
		t.Fatalf("admin grants = %d", len(roles[0].Grants))
	}
	var editor []Permission
	for _, grant := range roles[1].Grants {
		editor = append(editor, grant.Perm)
	}
	if !reflect.DeepEqual(editor, []Permission{PermFlagCreate, PermFlagUpdate, PermFlagDelete, PermStateWrite, PermSegmentManage}) {
		t.Fatalf("editor grants = %v", editor)
	}
	if err := z.PutRole(context.Background(), Role{Key: "admin", Name: "x", Type: "root"}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("edit built-in = %v", err)
	}
	for _, role := range []Role{
		{Key: "bad key", Name: "Invalid", Type: "root"},
		{Key: "role", Name: "Invalid", Type: "team"},
		{Key: "role", Name: "Invalid", Type: "root", Grants: []Grant{{Perm: "flag.unknown"}}},
		{Key: "role", Name: "Invalid", Type: "project", Grants: []Grant{{Perm: PermUserManage}}},
	} {
		if err := z.PutRole(context.Background(), role); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("PutRole(%+v) = %v", role, err)
		}
	}
	role := Role{Key: "deploy", Name: "Deploy", Type: "root", Grants: []Grant{{Perm: PermEnvManage}}}
	if err := z.PutRole(context.Background(), role); err != nil {
		t.Fatal(err)
	}
	if !z.RootRoleExists("deploy") {
		t.Fatal("custom root role not recognized")
	}
	if _, err := z.CreateUser(context.Background(), "user@example.test", "User", "correct horse", "unknown"); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("unknown root role = %v", err)
	}
	user, err := z.CreateUser(context.Background(), "deploy@example.test", "Deploy", "correct horse", "deploy")
	if err != nil {
		t.Fatal(err)
	}
	if err := z.DeleteRole(context.Background(), "deploy"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("delete role assigned to user = %v", err)
	}
	if err := z.PutRole(context.Background(), Role{Key: "deploy", Name: "Deploy", Type: "project"}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("change type of role assigned to user = %v", err)
	}
	if err := z.DeleteUser(context.Background(), user.ID); err != nil {
		t.Fatal(err)
	}
	if err := z.SetSetting(context.Background(), "default_root_role", []byte(`"deploy"`)); err != nil {
		t.Fatal(err)
	}
	if err := z.DeleteRole(context.Background(), "deploy"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("delete configured default role = %v", err)
	}
	if err := z.SetSetting(context.Background(), "default_root_role", []byte(`"viewer"`)); err != nil {
		t.Fatal(err)
	}
	if err := z.DeleteRole(context.Background(), "deploy"); err != nil {
		t.Fatalf("delete unused role = %v", err)
	}
}

func TestRBACStateSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rbac.db")
	db, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	z, err := NewAuthz(db)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	ctx := context.Background()
	u, err := z.CreateUser(ctx, "persist@example.test", "Persist", "correct horse", rootViewer)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	st, err := store.New(db)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := st.PutProject(ctx, store.Project{Key: "persist", Name: "Persist", Visibility: "private"}); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := z.PutRole(ctx, Role{Key: "persisted", Name: "Persisted", Type: "project", Grants: []Grant{{Perm: PermFlagUpdate}}}); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := z.PutGroup(ctx, Group{Key: "team", Name: "Team", Members: []int64{u.ID}}); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := z.SetAssignments(ctx, "persist", []Assignment{{PrincipalType: "group", PrincipalID: "team", Role: "persisted"}}); err != nil {
		db.Close()
		t.Fatal(err)
	}
	z.SetProjectVisibility("persist", "private")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := database.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	loaded, err := NewAuthz(reopened)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.RootRoleExists(rootAdmin) || !loaded.CanSeeProject(Principal{Kind: "user", UserID: u.ID}, "persist") {
		t.Fatal("RBAC roles, visibility, or membership did not survive reopen")
	}
	if got := loaded.Assignments("persist"); len(got) != 1 || got[0].Role != "persisted" {
		t.Fatalf("assignments after reopen = %+v", got)
	}
	loadedStore, err := store.New(reopened)
	if err != nil {
		t.Fatal(err)
	}
	if projects := loadedStore.Projects(); len(projects) != 2 || projects[1].Visibility != "private" {
		t.Fatalf("project visibility after reopen = %+v", projects)
	}
}

func TestProjectAssignmentsAndVisibility(t *testing.T) {
	z := newTestAuthz(t)
	ctx := context.Background()
	u, err := z.CreateUser(ctx, "member@example.test", "Member", "correct horse", rootViewer)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.New(z.db)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutProject(ctx, store.Project{Key: "private", Name: "Private", Visibility: "private"}); err != nil {
		t.Fatal(err)
	}
	z.SetProjectVisibility("private", "private")
	if err := z.PutRole(ctx, Role{Key: "writer", Name: "Writer", Type: "project", Grants: []Grant{{Perm: PermFlagUpdate}, {Perm: PermStateWrite, Envs: []string{"staging"}}}}); err != nil {
		t.Fatal(err)
	}
	if err := z.PutGroup(ctx, Group{Key: "engineering", Name: "Engineering", OIDCClaimValue: "eng", Members: []int64{u.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := z.SetAssignments(ctx, "private", []Assignment{{PrincipalType: "group", PrincipalID: "engineering", Role: "writer"}}); err != nil {
		t.Fatal(err)
	}
	principal := Principal{Kind: "user", UserID: u.ID, RootRole: rootViewer}
	if !z.CanSeeProject(principal, "private") {
		t.Fatal("group member cannot see private project")
	}
	if err := z.Authorize(principal, PermFlagUpdate, "private", ""); err != nil {
		t.Fatalf("group permission = %v", err)
	}
	if err := z.Authorize(principal, PermStateWrite, "private", "production"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("wrong environment = %v", err)
	}
	if err := z.Authorize(principal, PermStateWrite, "private", ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("missing environment = %v", err)
	}
	if err := z.SetAssignments(ctx, "private", []Assignment{{PrincipalType: "user", PrincipalID: "999", Role: "writer"}}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("unknown assignee = %v", err)
	}
	if err := z.SetAssignments(ctx, "missing", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown project = %v", err)
	}
	if err := z.DeleteUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if len(z.Assignments("private")) != 1 || z.Assignments("private")[0].PrincipalType != "group" || len(z.Groups()[0].Members) != 0 {
		t.Fatal("deleting user retained project or group access")
	}
}

func TestRootAndAPIKeyAuthorization(t *testing.T) {
	z := newTestAuthz(t)
	z.SetProjectVisibility("private-project", "private")
	if err := z.Authorize(Principal{Kind: "user", RootRole: rootEditor}, PermFlagUpdate, "open-project", ""); err != nil {
		t.Fatalf("editor open project = %v", err)
	}
	if err := z.Authorize(Principal{Kind: "user", RootRole: rootEditor}, PermFlagUpdate, "private-project", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("editor private project = %v", err)
	}
	if err := z.Authorize(Principal{Kind: "apikey", KeyType: KeyAdmin}, PermUserManage, "", ""); err != nil {
		t.Fatalf("admin API key = %v", err)
	}
	if err := z.Authorize(Principal{Kind: "apikey", KeyType: KeyServer}, PermFlagUpdate, "open-project", ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("server key = %v", err)
	}
	if err := z.Authorize(Principal{Kind: "user", RootRole: rootViewer}, PermFlagUpdate, "open-project", ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("viewer = %v", err)
	}
}

func TestOIDCGroupClaimParsingAndSync(t *testing.T) {
	z := newTestAuthz(t)
	ctx := context.Background()
	u, err := z.CreateUser(ctx, "oidc@example.test", "OIDC", "correct horse", rootViewer)
	if err != nil {
		t.Fatal(err)
	}
	if err := z.PutGroup(ctx, Group{Key: "mapped", Name: "Mapped", OIDCClaimValue: "eng"}); err != nil {
		t.Fatal(err)
	}
	if got := GroupsFromClaims(map[string]any{"groups": "eng"}, "groups"); !reflect.DeepEqual(got, []string{"eng"}) {
		t.Fatalf("single claim = %v", got)
	}
	if got := GroupsFromClaims(map[string]any{"groups": []any{"eng", 1}}, "groups"); !reflect.DeepEqual(got, []string{"eng"}) {
		t.Fatalf("array claim = %v", got)
	}
	if err := z.SyncOIDCGroups(ctx, u.ID, []string{"eng"}); err != nil {
		t.Fatal(err)
	}
	if len(z.Groups()[0].Members) != 1 {
		t.Fatalf("membership not added: %+v", z.Groups())
	}
	if err := z.SyncOIDCGroups(ctx, u.ID, nil); err != nil {
		t.Fatal(err)
	}
	if len(z.Groups()[0].Members) != 0 {
		t.Fatalf("missing claim did not revoke membership: %+v", z.Groups())
	}
}
