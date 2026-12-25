package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/redcapedev/bullship/internal/database"
	"github.com/redcapedev/bullship/internal/store"
)

var tester = Actor{ID: "u1", Name: "tester"}

func newRepo(t *testing.T) *Repo {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	clock := time.UnixMilli(1_700_000_000_000)
	return NewRepo(db, func() time.Time {
		clock = clock.Add(time.Second)
		return clock
	})
}

func startOnly() Graph {
	return Graph{Nodes: []Node{{ID: "start", Type: "start"}}}
}

func withLabel(label string) Graph {
	g := startOnly()
	g.Nodes[0].Label = label
	return g
}

func callerGraph(target string) Graph {
	g := startOnly()
	g.Nodes = append(g.Nodes, Node{ID: "sub", Type: "subflow", Params: map[string]any{"pipeline": target, "version": 1}})
	g.Edges = []Edge{{ID: "e1", Source: "start", Target: "sub"}}
	return g
}

func TestCreateSaveVersions(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	p, err := r.Create(ctx, "shop", "deploy", withLabel("one"), tester)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.ID) != 26 || p.Version != 1 {
		t.Fatalf("got id %q version %d", p.ID, p.Version)
	}
	p2, err := r.Save(ctx, p.ID, withLabel("two"), tester)
	if err != nil {
		t.Fatal(err)
	}
	if p2.Version != 2 || p2.Graph.Nodes[0].Label != "two" || len(p2.Versions) != 2 {
		t.Fatalf("got %+v", p2)
	}
	old, err := r.GetVersion(ctx, p.ID, 1)
	if err != nil || old.Nodes[0].Label != "one" {
		t.Fatalf("v1 = %+v, %v", old, err)
	}
	evs, err := r.Events(ctx, "", p.ID, 0)
	if err != nil || len(evs) != 2 || evs[0].Type != "pipeline.saved" || evs[1].Type != "pipeline.created" {
		t.Fatalf("events = %+v, %v", evs, err)
	}
}

func TestSaveValidates(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	p, err := r.Create(ctx, "shop", "deploy", startOnly(), tester)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Save(ctx, p.ID, Graph{}, tester)
	if !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
	got, err := r.Get(ctx, p.ID)
	if err != nil || got.Version != 1 || len(got.Versions) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	evs, err := r.Events(ctx, "pipeline.saved", p.ID, 0)
	if err != nil || len(evs) != 0 {
		t.Fatalf("events = %+v, %v", evs, err)
	}
	if _, err := r.Get(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestDeleteRefusedWhenCalled(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	child, err := r.Create(ctx, "shop", "child", startOnly(), tester)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := r.Create(ctx, "shop", "parent", callerGraph(child.ID), tester)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, child.ID, tester); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("err = %v", err)
	}
	if _, err := r.CreateRun(ctx, Run{PipelineID: parent.ID, Version: 1, Status: "running"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, parent.ID, tester); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("active run: err = %v", err)
	}
	runs, err := r.ActiveRuns(ctx)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
	if err := r.SetRun(ctx, runs[0].ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, parent.ID, tester); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, child.ID, tester); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get(ctx, child.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if _, err := r.GetVersion(ctx, child.ID, 1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("versions kept: err = %v", err)
	}
	evs, err := r.Events(ctx, "pipeline.deleted", child.ID, 0)
	if err != nil || len(evs) != 1 {
		t.Fatalf("events = %+v, %v", evs, err)
	}
	if err := r.Delete(ctx, child.ID, tester); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestEmptySlicesAndListOmitGraph(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	p, err := r.Create(ctx, "shop", "deploy", startOnly(), tester)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"edges":[]`) {
		t.Fatalf("json = %s", raw)
	}
	list, err := r.List(ctx)
	if err != nil || len(list) != 1 || list[0].Graph != nil {
		t.Fatalf("list = %+v, %v", list, err)
	}
	raw, err = json.Marshal(list[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"graph"`) {
		t.Fatalf("json = %s", raw)
	}
}

func TestReleasesLatestPerEnv(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	for _, rel := range []Release{
		{PipelineID: "p", Env: "dev", Version: "1.0", RunID: "r1"},
		{PipelineID: "p", Env: "dev", Version: "1.1", RunID: "r2"},
		{PipelineID: "p", Env: "prod", Version: "1.0", RunID: "r1"},
	} {
		if err := r.AddRelease(ctx, rel); err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.Releases(ctx)
	if err != nil || len(got) != 2 || got[0].Env != "dev" || got[0].Version != "1.1" || got[1].Version != "1.0" {
		t.Fatalf("got %+v, %v", got, err)
	}
	hist, err := r.ReleaseHistory(ctx, "p", "dev", 10)
	if err != nil || len(hist) != 2 || hist[0].Version != "1.1" {
		t.Fatalf("history = %+v", hist)
	}
}

func TestEventsFilter(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	actor := Actor{Type: "user", ID: "u1", Name: "tester"}
	for _, e := range []struct{ typ, target string }{{"run.started", "a"}, {"run.finished", "a"}, {"run.started", "b"}} {
		var data any
		if e.typ == "run.started" && e.target == "a" {
			data = map[string]string{"k": "v"}
		}
		if err := r.Record(ctx, actor, e.typ, e.target, data); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := r.Events(ctx, "run.started", "", 0); err != nil || len(got) != 2 || got[0].Target != "b" {
		t.Fatalf("by type: %+v", got)
	}
	if got, err := r.Events(ctx, "", "a", 0); err != nil || len(got) != 2 {
		t.Fatalf("by target: %+v", got)
	}
	if got, err := r.Events(ctx, "", "", 1); err != nil || len(got) != 1 {
		t.Fatalf("limit: %+v", got)
	}
	got, err := r.Events(ctx, "run.started", "a", 0)
	if err != nil || len(got) != 1 || string(got[0].Data) != `{"k":"v"}` || got[0].ActorType != "user" {
		t.Fatalf("both: %+v", got)
	}
}

func TestAppendLogKeepsTail(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	run, err := r.CreateRun(ctx, Run{PipelineID: "p", Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PutStep(ctx, Step{RunID: run.ID, NodeID: "n", Status: "running"}); err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("x", 1023) + "\n"
	for range 1536 {
		if err := r.AppendLog(ctx, run.ID, "n", line); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.AppendLog(ctx, run.ID, "n", "last\n"); err != nil {
		t.Fatal(err)
	}
	log, err := r.StepLog(ctx, run.ID, "n")
	if err != nil || utf8.RuneCountInString(log) > 1<<20 || !strings.HasSuffix(log, "last\n") {
		t.Fatalf("len %d, err %v", len(log), err)
	}
	for range 1100 {
		if err := r.AppendLog(ctx, run.ID, "n", strings.Repeat("é", 1000)+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	log, err = r.StepLog(ctx, run.ID, "n")
	if err != nil || utf8.RuneCountInString(log) != 1<<20 || !utf8.ValidString(log) || !strings.HasSuffix(log, "é\n") {
		t.Fatalf("multibyte: chars %d, err %v", utf8.RuneCountInString(log), err)
	}
	if err := r.AppendLog(ctx, run.ID, "missing", "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestRunLifecycle(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	run, err := r.CreateRun(ctx, Run{PipelineID: "p", Version: 1, Params: map[string]string{"a": "b"}, Actor: "tester"})
	if err != nil || run.Status != "pending" || run.StartedAt != nil {
		t.Fatalf("%+v, %v", run, err)
	}
	steps := []error{
		r.SetRun(ctx, run.ID, "running", ""),
		r.PutStep(ctx, Step{RunID: run.ID, NodeID: "n", Status: "running", Output: map[string]string{"k": "v"}}),
		r.AppendLog(ctx, run.ID, "n", "hello"),
		r.PutStep(ctx, Step{RunID: run.ID, NodeID: "n", Status: "succeeded"}),
		r.SetRun(ctx, run.ID, "failed", "boom"),
		r.SetRun(ctx, run.ID, "running", ""),
		r.SetRun(ctx, run.ID, "succeeded", ""),
	}
	for _, err := range steps {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.GetRun(ctx, run.ID)
	if err != nil || got.Status != "failed" || got.Error != "boom" || got.StartedAt == nil || got.FinishedAt == nil || got.Params["a"] != "b" {
		t.Fatalf("%+v, %v", got, err)
	}
	if len(got.Steps) != 1 || got.Steps[0].Status != "succeeded" || got.Steps[0].Log != "" {
		t.Fatalf("steps = %+v", got.Steps)
	}
	if log, err := r.StepLog(ctx, run.ID, "n"); err != nil || log != "hello" {
		t.Fatalf("log = %q", log)
	}
	if active, err := r.ActiveRuns(ctx); err != nil || len(active) != 0 {
		t.Fatalf("active = %+v", active)
	}
	if list, err := r.ListRuns(ctx, "p", 0); err != nil || len(list) != 1 || list[0].Steps != nil {
		t.Fatalf("list = %+v", list)
	}
	if err := r.SetRun(ctx, "nope", "running", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestFinishRunStoresStatusAndEventTogether(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	run, err := r.CreateRun(ctx, Run{PipelineID: "p", Version: 1, Actor: "tester"})
	if err != nil {
		t.Fatal(err)
	}
	finish := func(status string) error {
		return r.FinishRun(ctx, run.ID, status, "", Actor{Name: "tester"}, "run.finished", map[string]any{"status": status})
	}
	check := func(status string, events int) {
		t.Helper()
		got, err := r.GetRun(ctx, run.ID)
		if err != nil || string(got.Status) != status {
			t.Fatalf("status %q, want %q, %v", got.Status, status, err)
		}
		if evs, err := r.Events(ctx, "run.finished", run.ID, 0); err != nil || len(evs) != events {
			t.Fatalf("events %+v, want %d, %v", evs, events, err)
		}
	}
	if _, err := r.db.Exec(`CREATE TRIGGER no_events BEFORE INSERT ON events BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	if err := finish("succeeded"); err == nil {
		t.Fatal("the run ended although its event was not stored")
	}
	check("pending", 0)
	if _, err := r.db.Exec(`DROP TRIGGER no_events`); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"succeeded", "failed"} {
		if err := finish(status); err != nil {
			t.Fatal(err)
		}
		check("succeeded", 1)
	}
}

func TestChildRun(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	if _, ok, err := r.ChildRun(ctx, "p1", "sub"); ok || err != nil {
		t.Fatalf("got %v %v", ok, err)
	}
	c, err := r.CreateRun(ctx, Run{PipelineID: "x", Version: 1, ParentRunID: "p1", ParentNode: "sub", Actor: "tester"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.CreateRun(ctx, Run{PipelineID: "x", Version: 1, ParentRunID: "p1", ParentNode: "other", Actor: "tester"}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := r.ChildRun(ctx, "p1", "sub")
	if err != nil || !ok || got.ID != c.ID {
		t.Fatalf("got %+v %v %v", got, ok, err)
	}
}
