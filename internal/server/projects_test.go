package server

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/internal/config"
	"github.com/bullship-industries/bullship/internal/store"
)

func TestProjectsSeededWithDefault(t *testing.T) {
	app, _ := newTestApp(t)
	got := app.store.Projects()
	if len(got) != 1 || got[0] != (store.Project{Key: "default", Name: "Default", Visibility: "open"}) {
		t.Fatalf("%+v", got)
	}
}

func TestProjectCRUDAndDeleteRules(t *testing.T) {
	app, _ := newTestApp(t)
	st, ctx := app.store, context.Background()
	if err := st.PutProject(ctx, store.Project{Key: "Bad Key"}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("invalid key: %v", err)
	}
	if err := st.PutProject(ctx, store.Project{Key: "web"}); err != nil {
		t.Fatal(err)
	}
	if p := st.Projects()[1]; p.Key != "web" || p.Name != "web" {
		t.Fatalf("name default: %+v", p)
	}
	st.PutFlag(ctx, store.FlagDef{Key: "f", Project: "web"})
	if err := st.DeleteProject(ctx, "web"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("non-empty: %v", err)
	}
	if err := st.DeleteProject(ctx, "default"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("default: %v", err)
	}
	if err := st.DeleteProject(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	st.DeleteFlag(ctx, "f")
	if err := st.DeleteProject(ctx, "web"); err != nil {
		t.Fatal(err)
	}
	if len(st.Projects()) != 1 {
		t.Fatal("web still listed")
	}
}

func TestListFiltersByProject(t *testing.T) {
	app, _ := newTestApp(t)
	st, ctx := app.store, context.Background()
	st.PutProject(ctx, store.Project{Key: "web"})
	st.PutFlag(ctx, store.FlagDef{Key: "a"}) // project defaults
	st.PutFlag(ctx, store.FlagDef{Key: "b", Project: "web"})
	keys := func(vs []store.FlagView) (ks []string) {
		for _, v := range vs {
			ks = append(ks, v.Key+"@"+v.Project)
		}
		return
	}
	if got := keys(st.List("")); !reflect.DeepEqual(got, []string{"a@default", "b@web"}) {
		t.Fatal(got)
	}
	if got := keys(st.List("web")); !reflect.DeepEqual(got, []string{"b@web"}) {
		t.Fatal(got)
	}
	if got := st.List("nope"); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestPutFlagMovesBetweenProjects(t *testing.T) {
	app, _ := newTestApp(t)
	st, ctx := app.store, context.Background()
	st.PutProject(ctx, store.Project{Key: "web"})
	st.PutFlag(ctx, store.FlagDef{Key: "f", Description: "d"})
	if err := st.PutFlag(ctx, store.FlagDef{Key: "f", Project: "web"}); err != nil {
		t.Fatal(err)
	}
	if got := st.List("web"); len(got) != 1 || got[0].Key != "f" {
		t.Fatalf("not moved: %+v", got)
	}
	if err := st.PutFlag(ctx, store.FlagDef{Key: "f", Project: "nope"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown project: %v", err)
	}
	if got := st.List("web"); len(got) != 1 {
		t.Fatal("failed move changed the flag")
	}
}

func TestProjectsSurviveReopen(t *testing.T) {
	path := tmpDB(t)
	ctx := context.Background()
	app, err := New(config.Config{DBPath: path, AdminToken: testAdminToken})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.store.PutProject(ctx, store.Project{Key: "web", Name: "Web"}); err != nil {
		t.Fatal(err)
	}
	if err := app.store.PutFlag(ctx, store.FlagDef{Key: "f", Project: "web"}); err != nil {
		t.Fatal(err)
	}
	app.Close()
	app, err = New(config.Config{DBPath: path, AdminToken: testAdminToken})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if got := app.store.List("web"); len(got) != 1 || got[0].Key != "f" {
		t.Fatalf("after reopen: %+v", got)
	}
	if ps := app.store.Projects(); len(ps) != 2 || ps[1].Name != "Web" {
		t.Fatalf("projects after reopen: %+v", ps)
	}
}

func TestProjectRoutes(t *testing.T) {
	_, srv := newTestApp(t)
	if c, b := do(t, srv, "GET", "/api/projects", ""); c != 200 || b != `[{"key":"default","name":"Default","description":"","visibility":"open"}]`+"\n" {
		t.Fatalf("%d %q", c, b)
	}
	if c, _ := do(t, srv, "PUT", "/api/projects/web", `{"name":"Web","description":"site"}`); c != 200 {
		t.Fatal(c)
	}
	if c, _ := do(t, srv, "PUT", "/api/projects/BAD", `{}`); c != 400 {
		t.Fatal(c)
	}
	put(t, srv, "/api/flags/f", `{"description":"d","project":"web"}`)
	if c, _ := do(t, srv, "DELETE", "/api/projects/web", ""); c != 409 {
		t.Fatalf("non-empty delete = %d", c)
	}
	if c, _ := do(t, srv, "DELETE", "/api/projects/default", ""); c != 409 {
		t.Fatalf("default delete = %d", c)
	}
	if c, _ := do(t, srv, "DELETE", "/api/projects/nope", ""); c != 404 {
		t.Fatal(c)
	}
	do(t, srv, "DELETE", "/api/flags/f", "")
	if c, _ := do(t, srv, "DELETE", "/api/projects/web", ""); c != 200 {
		t.Fatal(c)
	}
}

func TestPutFlagProjectCodes(t *testing.T) {
	_, srv := newTestApp(t)
	if c, _ := do(t, srv, "PUT", "/api/flags/f", `{"project":"nope"}`); c != 404 {
		t.Fatalf("unknown project = %d", c)
	}
	if c, b := do(t, srv, "PUT", "/api/flags/f", `{"description":"d"}`); c != 200 || !strings.Contains(b, `"project":"default"`) {
		t.Fatalf("%d %q", c, b)
	}
}

func TestFlagsFilterErrors(t *testing.T) {
	_, srv := newTestApp(t)
	put(t, srv, "/api/projects/web", `{}`)
	put(t, srv, "/api/flags/a", `{}`)
	put(t, srv, "/api/flags/b", `{"project":"web"}`)
	if c, b := do(t, srv, "GET", "/api/flags?project=web", ""); c != 200 || !strings.Contains(b, `"key":"b"`) || strings.Contains(b, `"key":"a"`) {
		t.Fatalf("%d %q", c, b)
	}
	if c, b := do(t, srv, "GET", "/api/flags", ""); c != 200 || !strings.Contains(b, `"key":"a"`) || !strings.Contains(b, `"key":"b"`) {
		t.Fatalf("all: %d %q", c, b)
	}
	if c, _ := do(t, srv, "GET", "/api/flags?project=nope", ""); c != 404 {
		t.Fatalf("unknown = %d", c)
	}
	if c, _ := do(t, srv, "GET", "/api/flags?project=Bad%20Key", ""); c != 400 {
		t.Fatalf("malformed = %d", c)
	}
}
