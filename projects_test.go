package main

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestProjectsSeededWithDefault(t *testing.T) {
	app, _ := newTestApp(t)
	got := app.store.Projects()
	if len(got) != 1 || got[0] != (Project{Key: "default", Name: "Default"}) {
		t.Fatalf("%+v", got)
	}
}

func TestProjectCRUDAndDeleteRules(t *testing.T) {
	app, _ := newTestApp(t)
	st, ctx := app.store, context.Background()
	if err := st.PutProject(ctx, Project{Key: "Bad Key"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid key: %v", err)
	}
	if err := st.PutProject(ctx, Project{Key: "web"}); err != nil {
		t.Fatal(err)
	}
	if p := st.Projects()[1]; p.Key != "web" || p.Name != "web" {
		t.Fatalf("name default: %+v", p)
	}
	st.PutFlag(ctx, FlagDef{Key: "f", Project: "web"})
	if err := st.DeleteProject(ctx, "web"); !errors.Is(err, ErrConflict) {
		t.Fatalf("non-empty: %v", err)
	}
	if err := st.DeleteProject(ctx, "default"); !errors.Is(err, ErrConflict) {
		t.Fatalf("default: %v", err)
	}
	if err := st.DeleteProject(ctx, "nope"); !errors.Is(err, ErrNotFound) {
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
	st.PutProject(ctx, Project{Key: "web"})
	st.PutFlag(ctx, FlagDef{Key: "a"}) // project defaults
	st.PutFlag(ctx, FlagDef{Key: "b", Project: "web"})
	keys := func(vs []FlagView) (ks []string) {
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
	st.PutProject(ctx, Project{Key: "web"})
	st.PutFlag(ctx, FlagDef{Key: "f", Description: "d"})
	if err := st.PutFlag(ctx, FlagDef{Key: "f", Project: "web"}); err != nil {
		t.Fatal(err)
	}
	if got := st.List("web"); len(got) != 1 || got[0].Key != "f" {
		t.Fatalf("not moved: %+v", got)
	}
	if err := st.PutFlag(ctx, FlagDef{Key: "f", Project: "nope"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown project: %v", err)
	}
	if got := st.List("web"); len(got) != 1 {
		t.Fatal("failed move changed the flag")
	}
}

func TestProjectsSurviveReopen(t *testing.T) {
	path := tmpDB(t)
	ctx := context.Background()
	app, err := newApp(Config{DBPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.store.PutProject(ctx, Project{Key: "web", Name: "Web"}); err != nil {
		t.Fatal(err)
	}
	if err := app.store.PutFlag(ctx, FlagDef{Key: "f", Project: "web"}); err != nil {
		t.Fatal(err)
	}
	app.Close()
	app, err = newApp(Config{DBPath: path})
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
