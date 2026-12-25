package server

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/redcapedev/bullship/internal/config"
	"github.com/redcapedev/bullship/internal/store"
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

func TestFlagDetails(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/projects/web", `{"name":"Web"}`)
	details := func() store.FlagDetails {
		t.Helper()
		var flags []store.FlagView
		getJSON(t, srv, "/api/flags", &flags)
		return flags[0].FlagDetails
	}
	full := store.FlagDetails{Owner: "Team Żółw", Purpose: "release", RemoveBy: "2020-02-29"}
	for _, step := range []struct {
		body string
		want store.FlagDetails
	}{
		{`{}`, store.FlagDetails{}},
		{`{"owner":"Team Żółw","purpose":"release","remove_by":"2020-02-29"}`, full},
		{`{"description":"new"}`, full},
		{`{"owner":null,"purpose":null,"remove_by":null}`, full},
		{`{"project":"web"}`, full},
		{`{"project":"web","purpose":"","remove_by":""}`, store.FlagDetails{Owner: "Team Żółw"}},
	} {
		code, body := do(t, srv, "PUT", "/api/flags/f", step.body)
		var saved store.FlagDef
		mustNil(t, json.Unmarshal([]byte(body), &saved))
		if code != 200 || saved.FlagDetails != step.want || details() != step.want {
			t.Fatalf("%s: %d %s, listed %+v, want %+v", step.body, code, body, details(), step.want)
		}
	}
	for _, body := range []string{
		`{"project":"web","owner":" x"}`, `{"project":"web","owner":"x\ny"}`, `{"project":"web","owner":"` + strings.Repeat("x", 201) + `"}`,
		`{"project":"web","purpose":"Release"}`, `{"project":"web","remove_by":"2026-02-30"}`, `{"project":"web","remove_by":"2026-2-3"}`, `{"project":"web","owner":7}`,
	} {
		if code, answer := do(t, srv, "PUT", "/api/flags/f", body); code != 400 {
			t.Errorf("%s: %d %s, want 400", body, code, answer)
		}
	}
	if got := details(); got != (store.FlagDetails{Owner: "Team Żółw"}) {
		t.Fatalf("a refused write changed the flag: %+v", got)
	}

	reopened, err := store.New(a.db)
	mustNil(t, err)
	if got := reopened.List("")[0].FlagDetails; got.Owner != "Team Żółw" {
		t.Fatalf("after a restart: %+v", got)
	}

	put(t, srv, "/api/flags/f", `{"project":"web","owner":"Ops"}`)
	var before, after string
	mustNil(t, a.db.QueryRow(`SELECT before_state,data FROM events WHERE type='flag.updated' ORDER BY id DESC LIMIT 1`).Scan(&before, &after))
	if !strings.Contains(before, `"owner":"Team Żółw"`) || !strings.Contains(after, `"owner":"Ops"`) {
		t.Fatalf("audit %s -> %s", before, after)
	}

	do(t, srv, "DELETE", "/api/flags/f", "")
	put(t, srv, "/api/flags/f", `{"project":"web"}`)
	if got := details(); got != (store.FlagDetails{}) {
		t.Fatalf("recreated flag kept %+v", got)
	}

	token, _ := sessionToken(t, a, "viewer")
	if code, _ := doSession(t, srv, token, "PUT", "/api/flags/f", `{"project":"web","owner":"me"}`); code != 403 {
		t.Fatalf("viewer: %d, want 403", code)
	}
}

func TestFlagDetailsConcurrentFields(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{}`)
	var wg sync.WaitGroup
	for _, body := range []string{`{"owner":"Ops"}`, `{"purpose":"permission"}`, `{"remove_by":"2030-01-01"}`} {
		wg.Go(func() {
			if code, answer := do(t, srv, "PUT", "/api/flags/f", body); code != 200 {
				t.Errorf("%s: %d %s", body, code, answer)
			}
		})
	}
	wg.Wait()
	if got := a.store.List("")[0].FlagDetails; got != (store.FlagDetails{Owner: "Ops", Purpose: "permission", RemoveBy: "2030-01-01"}) {
		t.Fatalf("lost a field: %+v", got)
	}
}

func TestFlagDetailsDoNotReachSDKs(t *testing.T) {
	a, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"d"}`)
	before, _ := a.store.Config("production", nil)
	changed, cancel, _ := a.store.Broker.Subscribe("production")
	defer cancel()
	put(t, srv, "/api/flags/f", `{"description":"d","owner":"Ops"}`)
	after, _ := a.store.Config("production", nil)
	select {
	case <-changed:
		t.Fatal("a stream was woken")
	default:
	}
	if before.Version != after.Version {
		t.Fatalf("version %d became %d", before.Version, after.Version)
	}
	put(t, srv, "/api/flags/f", `{"description":"e"}`)
	select {
	case <-changed:
	default:
		t.Fatal("a new description woke no stream")
	}
}
