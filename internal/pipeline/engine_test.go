package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redcapedev/bullship/eval"
	"github.com/redcapedev/bullship/internal/database"
	"github.com/redcapedev/bullship/internal/store"
)

type fakeFlags struct {
	db     *sql.DB
	mu     sync.Mutex
	states map[string]store.State
}

func (f *fakeFlags) StateOf(env, key string) (store.State, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st, ok := f.states[env+"/"+key]
	return st, ok
}

func (f *fakeFlags) WithTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (f *fakeFlags) PutStateTx(_ context.Context, _ *sql.Tx, env, key string, st store.State) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states[env+"/"+key] = st
	return nil
}

func (f *fakeFlags) Envs() []store.Env { return []store.Env{{Key: "dev"}, {Key: "prod"}} }

func engineRepo(t *testing.T) *Repo {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	var n atomic.Int64
	return NewRepo(db, func() time.Time { return time.UnixMilli(1_700_000_000_000 + n.Add(1)) })
}

func newEngine(t *testing.T, r *Repo, f Flags) *Engine {
	t.Helper()
	e := NewEngine(r, f, nil, time.Now)
	e.Tick = 10 * time.Millisecond
	t.Cleanup(e.Stop)
	return e
}

func setup(t *testing.T) (*Engine, *Repo, *fakeFlags) {
	r := engineRepo(t)
	f := &fakeFlags{db: r.db, states: map[string]store.State{}}
	return newEngine(t, r, f), r, f
}

func chain(nodes ...Node) Graph {
	g := Graph{Nodes: append([]Node{{ID: "start", Type: "start"}}, nodes...)}
	for i := 1; i < len(g.Nodes); i++ {
		g.Edges = append(g.Edges, Edge{ID: fmt.Sprintf("e%d", i), Source: g.Nodes[i-1].ID, Target: g.Nodes[i].ID})
	}
	return g
}

func declare(g Graph, params ...map[string]any) Graph {
	var decl []any
	for _, p := range params {
		decl = append(decl, p)
	}
	g.Nodes[0].Params = map[string]any{"params": decl}
	return g
}

func create(t *testing.T, r *Repo, g Graph) Pipeline {
	t.Helper()
	p, err := r.Create(context.Background(), "shop", "deploy", g, tester)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func start(t *testing.T, e *Engine, id string, params map[string]string) Run {
	t.Helper()
	run, err := e.StartRun(context.Background(), id, 0, params, tester)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitRun(t *testing.T, r *Repo, id, status string) Run {
	t.Helper()
	var run Run
	eventually(t, "run "+status, func() bool {
		var err error
		if run, err = r.GetRun(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		if final(StepState(run.Status)) && run.Status != status {
			t.Fatalf("run %s, want %s: %s", run.Status, status, run.Error)
		}
		return run.Status == status
	})
	return run
}

func waitStep(t *testing.T, r *Repo, runID, node string, status StepState) Step {
	t.Helper()
	var s Step
	eventually(t, node+" "+string(status), func() bool {
		run, err := r.GetRun(context.Background(), runID)
		if err != nil {
			t.Fatal(err)
		}
		s = stepOf(run, node)
		return s.Status == status
	})
	return s
}

func TestRunLinear(t *testing.T) {
	ctx := context.Background()
	e, r, _ := setup(t)
	g := declare(chain(
		Node{ID: "pause", Type: "wait", Params: map[string]any{"seconds": 0}},
		Node{ID: "ship", Type: "promote", Params: map[string]any{"env": "prod", "version": "${param.tag}"}},
	), map[string]any{"name": "tag"})
	p := create(t, r, g)
	run := start(t, e, p.ID, map[string]string{"tag": "v1"})
	done := waitRun(t, r, run.ID, "succeeded")
	for _, s := range done.Steps {
		if s.Status != "succeeded" {
			t.Fatalf("step %s %s", s.NodeID, s.Status)
		}
	}
	rels, err := r.ReleaseHistory(ctx, p.ID, "prod", 0)
	if err != nil || len(rels) != 1 || rels[0].Version != "v1" || rels[0].RunID != run.ID {
		t.Fatalf("releases %+v %v", rels, err)
	}
	evs, _ := r.Events(ctx, "", run.ID, 0)
	if len(evs) < 2 || evs[0].Type != "run.finished" || !strings.Contains(string(evs[0].Data), "succeeded") {
		t.Fatalf("events %+v", evs)
	}
	if evs, _ := r.Events(ctx, "release.promoted", "", 0); len(evs) != 1 {
		t.Fatalf("release events %+v", evs)
	}
}

func TestStartRunInvalidParams(t *testing.T) {
	e, r, _ := setup(t)
	p := create(t, r, startOnly())
	_, err := e.StartRun(context.Background(), p.ID, 0, map[string]string{"nope": "1"}, tester)
	if !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("got %v", err)
	}
	if runs, _ := r.ListRuns(context.Background(), p.ID, 0); len(runs) != 0 {
		t.Fatalf("runs %+v", runs)
	}
}

func TestExpansionErrorFailsStep(t *testing.T) {
	e, r, _ := setup(t)
	p := create(t, r, chain(Node{ID: "hook", Type: "http", Params: map[string]any{"url": "${steps.start.output.nope}"}}))
	run := start(t, e, p.ID, nil)
	done := waitRun(t, r, run.ID, "failed")
	if s := stepOf(done, "hook"); s.Status != "failed" || !strings.Contains(s.Error, "unknown variable") {
		t.Fatalf("step %+v", s)
	}
}

func TestApprovalApproveAndReject(t *testing.T) {
	ctx := context.Background()
	e, r, _ := setup(t)
	p := create(t, r, chain(Node{ID: "ok", Type: "approval"}))

	run := start(t, e, p.ID, nil)
	waitStep(t, r, run.ID, "ok", "waiting")
	waitRun(t, r, run.ID, "waiting")
	if err := e.Decide(ctx, run.ID, "start", true, "", tester); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("decide start: %v", err)
	}
	if err := e.Decide(ctx, run.ID, "ok", true, "go", tester); err != nil {
		t.Fatal(err)
	}
	waitRun(t, r, run.ID, "succeeded")
	if err := e.Decide(ctx, run.ID, "ok", true, "", tester); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second decide: %v", err)
	}
	if evs, _ := r.Events(ctx, "step.approved", run.ID, 0); len(evs) != 1 {
		t.Fatalf("approved events %+v", evs)
	}

	run2 := start(t, e, p.ID, nil)
	waitStep(t, r, run2.ID, "ok", "waiting")
	if err := e.Decide(ctx, run2.ID, "ok", false, "too late", tester); err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, r, run2.ID, "failed")
	if s := stepOf(done, "ok"); s.Status != "failed" || s.Error != "rejected: too late" {
		t.Fatalf("step %+v", s)
	}
	if evs, _ := r.Events(ctx, "step.rejected", run2.ID, 0); len(evs) != 1 {
		t.Fatalf("rejected events %+v", evs)
	}
}

func TestCancelWhileWaiting(t *testing.T) {
	ctx := context.Background()
	e, r, _ := setup(t)
	p := create(t, r, chain(Node{ID: "pause", Type: "wait", Params: map[string]any{"seconds": 60}}, Node{ID: "after", Type: "wait", Params: map[string]any{"seconds": 0}}))
	run := start(t, e, p.ID, nil)
	sig, unsub := e.Subscribe(run.ID)
	defer unsub()
	waitStep(t, r, run.ID, "pause", "waiting")
	select {
	case <-sig:
	default:
	}
	if err := e.Cancel(ctx, run.ID, tester); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sig:
	case <-time.After(time.Second):
		t.Fatal("no signal")
	}
	waitStep(t, r, run.ID, "pause", "cancelled")
	done := waitRun(t, r, run.ID, "cancelled")
	if s := stepOf(done, "after"); s.Status != "" {
		t.Fatalf("after ran: %+v", s)
	}
	if err := e.Cancel(ctx, run.ID, tester); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second cancel: %v", err)
	}
	if evs, _ := r.Events(ctx, "run.cancelled", run.ID, 0); len(evs) != 1 {
		t.Fatalf("cancel events %+v", evs)
	}
}

func TestFlagBlockSetsState(t *testing.T) {
	ctx := context.Background()
	e, r, f := setup(t)
	f.states["prod/checkout"] = store.State{Default: []byte(`"off"`), Rules: []eval.Rule{{}}}
	p := create(t, r, chain(Node{ID: "on", Type: "flag", Params: map[string]any{"env": "prod", "flag": "checkout", "enabled": "true", "default": "on"}}))
	waitRun(t, r, start(t, e, p.ID, nil).ID, "succeeded")
	st, _ := f.StateOf("prod", "checkout")
	if !st.Enabled || string(st.Default) != `"on"` || len(st.Rules) != 1 {
		t.Fatalf("state %+v", st)
	}
	if evs, _ := r.Events(ctx, "flag.set_by_pipeline", "", 0); len(evs) != 1 {
		t.Fatalf("events %+v", evs)
	}

	p2 := create(t, r, chain(Node{ID: "off", Type: "flag", Params: map[string]any{"env": "prod", "flag": "checkout", "enabled": false}}))
	waitRun(t, r, start(t, e, p2.ID, nil).ID, "succeeded")
	if st, _ := f.StateOf("prod", "checkout"); st.Enabled || string(st.Default) != `"on"` {
		t.Fatalf("state %+v", st)
	}
}

func TestFlagGateTimeout(t *testing.T) {
	e, r, f := setup(t)
	f.states["prod/checkout"] = store.State{}
	p := create(t, r, chain(Node{ID: "gate", Type: "flag_gate", Params: map[string]any{"env": "prod", "flag": "checkout", "enabled": true, "timeout": 0.05}}))
	done := waitRun(t, r, start(t, e, p.ID, nil).ID, "failed")
	if s := stepOf(done, "gate"); s.Error != "timeout" {
		t.Fatalf("step %+v", s)
	}

	run := start(t, e, p.ID, nil)
	f.PutStateTx(context.Background(), nil, "prod", "checkout", store.State{Enabled: true})
	waitRun(t, r, run.ID, "succeeded")
}

func TestHTTPBlock(t *testing.T) {
	var okHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/fail" {
			w.WriteHeader(500)
			w.Write([]byte("boom " + strings.Repeat("x", 5000)))
			return
		}
		okHits.Add(1)
	}))
	defer srv.Close()
	e, r, _ := setup(t)
	g := chain(
		Node{ID: "hook", Type: "http", Params: map[string]any{"url": srv.URL + "/fail", "method": "POST", "body": "{}"}},
		Node{ID: "alert", Type: "http", Params: map[string]any{"url": srv.URL + "/ok", "expect": 200}},
	)
	g.Edges[1].On = "failure"
	p := create(t, r, g)
	run := start(t, e, p.ID, nil)
	done := waitRun(t, r, run.ID, "succeeded")
	if s := stepOf(done, "hook"); s.Status != "failed" {
		t.Fatalf("hook %+v", s)
	}
	if s := stepOf(done, "alert"); s.Status != "succeeded" || okHits.Load() != 1 {
		t.Fatalf("alert %+v hits %d", s, okHits.Load())
	}
	log, _ := r.StepLog(context.Background(), run.ID, "hook")
	if !strings.Contains(log, "boom") || len(log) > 4200 {
		t.Fatalf("log %d bytes: %.80q", len(log), log)
	}
}

func TestFailureWithoutEdgeFailsRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }))
	defer srv.Close()
	e, r, _ := setup(t)
	p := create(t, r, chain(Node{ID: "hook", Type: "http", Params: map[string]any{"url": srv.URL}}, Node{ID: "next", Type: "wait", Params: map[string]any{"seconds": 0}}))
	done := waitRun(t, r, start(t, e, p.ID, nil).ID, "failed")
	if s := stepOf(done, "next"); s.Status != "skipped" || s.Error == "" {
		t.Fatalf("next %+v", s)
	}
	if !strings.Contains(done.Error, "hook") {
		t.Fatalf("error %q", done.Error)
	}
}

func TestMetricGate(t *testing.T) {
	var value atomic.Value
	value.Store("0.5")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/v1/query" || req.URL.Query().Get("query") != "errors" {
			w.WriteHeader(400)
			return
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"%s"]}]}}`, value.Load())
	}))
	defer srv.Close()
	e, r, _ := setup(t)
	p := create(t, r, chain(Node{ID: "gate", Type: "metric_gate", Params: map[string]any{"url": srv.URL, "query": "errors", "op": "<", "value": 1, "for": 0.05, "interval": 0.01}}))
	waitRun(t, r, start(t, e, p.ID, nil).ID, "succeeded")
	value.Store("2")
	done := waitRun(t, r, start(t, e, p.ID, nil).ID, "failed")
	if s := stepOf(done, "gate"); !strings.Contains(s.Error, "2") {
		t.Fatalf("step %+v", s)
	}
}

func TestSubflowRunsChild(t *testing.T) {
	ctx := context.Background()
	e, r, _ := setup(t)
	child := create(t, r, declare(chain(Node{ID: "ship", Type: "promote", Params: map[string]any{"env": "dev", "version": "${param.x}"}}), map[string]any{"name": "x"}))
	parent := create(t, r, chain(Node{ID: "sub", Type: "subflow", Params: map[string]any{"pipeline": child.ID, "version": 1, "params": map[string]any{"x": "${run.id}"}}}))
	run := start(t, e, parent.ID, nil)
	done := waitRun(t, r, run.ID, "succeeded")
	c, ok, err := r.ChildRun(ctx, run.ID, "sub")
	if err != nil || !ok {
		t.Fatalf("child %v %v", ok, err)
	}
	if c.Status != "succeeded" || c.Params["x"] != run.ID || c.Actor != tester.Name || stepOf(done, "sub").Output["run"] != c.ID {
		t.Fatalf("child %+v parent %+v", c, done)
	}
}

func TestRollbackStartsPreviousRun(t *testing.T) {
	ctx := context.Background()
	e, r, _ := setup(t)
	g := declare(Graph{
		Nodes: []Node{
			{ID: "start", Type: "start"},
			{ID: "ship", Type: "promote", Params: map[string]any{"env": "prod", "version": "${param.tag}"}},
			{ID: "boom", Type: "container", Params: map[string]any{"image": "x"}},
			{ID: "back", Type: "rollback", Params: map[string]any{"env": "prod"}},
		},
		Edges: []Edge{
			{ID: "e1", Source: "start", Target: "ship", When: &Cond{Param: "mode", Op: "==", Value: "deploy"}},
			{ID: "e2", Source: "ship", Target: "boom", When: &Cond{Param: "fail", Op: "==", Value: "yes"}},
			{ID: "e3", Source: "start", Target: "back", When: &Cond{Param: "mode", Op: "==", Value: "rollback"}},
		},
	}, map[string]any{"name": "tag", "default": ""}, map[string]any{"name": "mode", "default": "deploy"}, map[string]any{"name": "fail", "default": "no"})
	p := create(t, r, g)
	g.Nodes[1].Label = "v2"
	if _, err := r.Save(ctx, p.ID, g, tester); err != nil {
		t.Fatal(err)
	}
	rollback := map[string]string{"mode": "rollback"}

	early := waitRun(t, r, start(t, e, p.ID, rollback).ID, "failed")
	if s := stepOf(early, "back"); s.Error != "nothing to roll back to" {
		t.Fatalf("back %+v", s)
	}
	run1, err := e.StartRun(ctx, p.ID, 1, map[string]string{"tag": "v1"}, tester)
	if err != nil {
		t.Fatal(err)
	}
	waitRun(t, r, run1.ID, "succeeded")
	waitRun(t, r, start(t, e, p.ID, map[string]string{"tag": "v1.5", "fail": "yes"}).ID, "failed")
	waitRun(t, r, start(t, e, p.ID, map[string]string{"tag": "v2"}).ID, "succeeded")
	waitRun(t, r, start(t, e, p.ID, map[string]string{"tag": "v2"}).ID, "succeeded")

	rb := waitRun(t, r, start(t, e, p.ID, rollback).ID, "succeeded")
	c, ok, _ := r.ChildRun(ctx, rb.ID, "back")
	if !ok || c.Version != 1 || c.Params["tag"] != "v1" {
		t.Fatalf("child %+v", c)
	}
	rels, _ := r.ReleaseHistory(ctx, p.ID, "prod", 1)
	if len(rels) != 1 || rels[0].Version != "v1" || rels[0].RunID != c.ID {
		t.Fatalf("releases %+v", rels)
	}
}

func TestEngineResumesAfterRestart(t *testing.T) {
	ctx := context.Background()
	r := engineRepo(t)
	f := &fakeFlags{db: r.db, states: map[string]store.State{}}
	e := newEngine(t, r, f)
	p := create(t, r, chain(Node{ID: "ok", Type: "approval"}, Node{ID: "pause", Type: "wait", Params: map[string]any{"seconds": 0}}))
	run := start(t, e, p.ID, nil)
	waitStep(t, r, run.ID, "ok", "waiting")
	before, _ := r.GetRun(ctx, run.ID)
	e.Stop()
	after, _ := r.GetRun(ctx, run.ID)
	if after.Status != "waiting" || stepOf(after, "ok").Status != "waiting" {
		t.Fatalf("after stop %+v", after)
	}

	e2 := newEngine(t, r, f)
	if err := e2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	decide(t, e2, run.ID, "ok")
	done := waitRun(t, r, run.ID, "succeeded")
	if !stepOf(done, "start").StartedAt.Equal(*stepOf(before, "start").StartedAt) {
		t.Fatal("start step rewritten")
	}
	if stepOf(done, "pause").Status != "succeeded" {
		t.Fatalf("pause %+v", stepOf(done, "pause"))
	}
}

func TestResumeSubflowFindsChild(t *testing.T) {
	ctx := context.Background()
	r := engineRepo(t)
	f := &fakeFlags{db: r.db, states: map[string]store.State{}}
	e := newEngine(t, r, f)
	child := create(t, r, chain(Node{ID: "ok", Type: "approval"}))
	parent := create(t, r, chain(Node{ID: "sub", Type: "subflow", Params: map[string]any{"pipeline": child.ID, "version": 1}}))
	run := start(t, e, parent.ID, nil)
	var c Run
	eventually(t, "child run", func() bool {
		var ok bool
		c, ok, _ = r.ChildRun(ctx, run.ID, "sub")
		return ok
	})
	waitStep(t, r, c.ID, "ok", "waiting")
	e.Stop()

	e2 := newEngine(t, r, f)
	if err := e2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	decide(t, e2, c.ID, "ok")
	waitRun(t, r, run.ID, "succeeded")
	if runs, _ := r.ListRuns(ctx, child.ID, 0); len(runs) != 1 {
		t.Fatalf("child runs %d", len(runs))
	}
}

func stepOf(run Run, node string) Step {
	for _, s := range run.Steps {
		if s.NodeID == node {
			return s
		}
	}
	return Step{}
}

func decide(t *testing.T, e *Engine, runID, node string) {
	t.Helper()
	eventually(t, "approval registered", func() bool {
		err := e.Decide(context.Background(), runID, node, true, "", tester)
		if err != nil && !errors.Is(err, store.ErrConflict) {
			t.Fatal(err)
		}
		return err == nil
	})
}

func TestDecideRace(t *testing.T) {
	ctx := context.Background()
	e, r, _ := setup(t)
	p := create(t, r, chain(Node{ID: "ok", Type: "approval"}))
	run := start(t, e, p.ID, nil)
	waitStep(t, r, run.ID, "ok", "waiting")
	errs := make(chan error, 2)
	for _, approve := range []bool{true, false} {
		go func() { errs <- e.Decide(ctx, run.ID, "ok", approve, "race", tester) }()
	}
	wins := 0
	for range 2 {
		err := <-errs
		if err == nil {
			wins++
		} else if !errors.Is(err, store.ErrConflict) {
			t.Fatal(err)
		}
	}
	if wins != 1 {
		t.Fatalf("%d decisions won", wins)
	}
	eventually(t, "run final", func() bool {
		got, _ := r.GetRun(ctx, run.ID)
		return final(StepState(got.Status))
	})
	a, _ := r.Events(ctx, "step.approved", run.ID, 0)
	b, _ := r.Events(ctx, "step.rejected", run.ID, 0)
	if len(a)+len(b) != 1 {
		t.Fatalf("events %d approved %d rejected", len(a), len(b))
	}
}

func TestDecideAfterCancel(t *testing.T) {
	ctx := context.Background()
	e, r, _ := setup(t)
	p := create(t, r, chain(Node{ID: "ok", Type: "approval"}))
	run := start(t, e, p.ID, nil)
	waitStep(t, r, run.ID, "ok", "waiting")
	if err := e.Cancel(ctx, run.ID, tester); err != nil {
		t.Fatal(err)
	}
	if err := e.Decide(ctx, run.ID, "ok", true, "", tester); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("got %v", err)
	}
	waitStep(t, r, run.ID, "ok", "cancelled")
	if evs, _ := r.Events(ctx, "step.approved", run.ID, 0); len(evs) != 0 {
		t.Fatalf("events %+v", evs)
	}
	e.mu.Lock()
	left := len(e.decisions)
	e.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d decision channels left", left)
	}
}

func windowGraph(from, to, mode string) Graph {
	return chain(Node{ID: "win", Type: "window", Params: map[string]any{"days": "*", "from": from, "to": to, "mode": mode}})
}

func TestWindowBlock(t *testing.T) {
	e, r, _ := setup(t)
	now := time.Now().UTC()
	closed := windowGraph(now.Add(2*time.Hour).Format("15:04"), now.Add(3*time.Hour).Format("15:04"), "fail")
	done := waitRun(t, r, start(t, e, create(t, r, closed).ID, nil).ID, "failed")
	if s := stepOf(done, "win"); !strings.Contains(s.Error, "outside window") {
		t.Fatalf("step %+v", s)
	}
	done = waitRun(t, r, start(t, e, create(t, r, windowGraph("09:00", "10:00", "later")).ID, nil).ID, "failed")
	if s := stepOf(done, "win"); s.Error != `invalid mode "later"` {
		t.Fatalf("step %+v", s)
	}

	opening := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	var clock atomic.Value
	clock.Store(opening.Add(-50 * time.Millisecond))
	ew := NewEngine(r, &fakeFlags{db: r.db, states: map[string]store.State{}}, nil, func() time.Time { return clock.Load().(time.Time) })
	ew.Tick = 10 * time.Millisecond
	t.Cleanup(ew.Stop)
	run := start(t, ew, create(t, r, windowGraph("09:00", "10:00", "wait")).ID, nil)
	waitStep(t, r, run.ID, "win", "waiting")
	clock.Store(opening)
	waitRun(t, r, run.ID, "succeeded")
}

func TestHTTPExpectMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	e, r, _ := setup(t)
	p := create(t, r, chain(Node{ID: "hook", Type: "http", Params: map[string]any{"url": srv.URL, "expect": 201}}))
	done := waitRun(t, r, start(t, e, p.ID, nil).ID, "failed")
	if s := stepOf(done, "hook"); s.Error != "status 200, want 201" || s.Output["status"] != "200" {
		t.Fatalf("step %+v", s)
	}
}

func TestDecideDuringStopIsKept(t *testing.T) {
	ctx := context.Background()
	r := engineRepo(t)
	f := &fakeFlags{db: r.db, states: map[string]store.State{}}
	for i := range 20 {
		e := newEngine(t, r, f)
		p := create(t, r, chain(Node{ID: "ok", Type: "approval"}))
		run := start(t, e, p.ID, nil)
		waitStep(t, r, run.ID, "ok", "waiting")
		e.mu.Lock()
		e.stop(errStopped)
		e.mu.Unlock()
		if i%2 == 0 {
			time.Sleep(time.Millisecond)
		}
		err := e.Decide(ctx, run.ID, "ok", true, "", tester)
		if err != nil && !errors.Is(err, store.ErrConflict) {
			t.Fatal(err)
		}
		e.Stop()
		evs, _ := r.Events(ctx, "step.approved", run.ID, 0)
		got, _ := r.GetRun(ctx, run.ID)
		s := stepOf(got, "ok")
		if err == nil && (len(evs) != 1 || s.Status != "succeeded") {
			t.Fatalf("accepted decision lost: step %s, %d events", s.Status, len(evs))
		}
		if err != nil && (len(evs) != 0 || s.Status != "waiting") {
			t.Fatalf("refused decision applied: step %s, %d events", s.Status, len(evs))
		}
		e2 := newEngine(t, r, f)
		if err := e2.Start(ctx); err != nil {
			t.Fatal(err)
		}
		if err != nil {
			decide(t, e2, run.ID, "ok")
		}
		waitRun(t, r, run.ID, "succeeded")
		e2.Stop()
	}
}
