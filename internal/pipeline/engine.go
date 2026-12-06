package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"sync"
	"time"

	"github.com/bullship-industries/bullship/internal/kube"
	"github.com/bullship-industries/bullship/internal/store"
)

var (
	errStopped   = errors.New("engine stopped")
	errCancelled = errors.New("run cancelled")
)

type Flags interface {
	StateOf(env, key string) (store.State, bool)
	PutState(ctx context.Context, env, key string, st store.State) error
	Envs() []store.Env
}

type decision struct {
	approve bool
	comment string
}

type active struct {
	cancel    context.CancelCauseFunc
	cancelled bool
}

type update struct {
	id      string
	status  StepState
	output  map[string]string
	err     string
	final   bool
	stopped bool
}

type Engine struct {
	Tick time.Duration

	repo   *Repo
	flags  Flags
	jobs   kube.Jobs
	now    func() time.Time
	client *http.Client

	jobDefaults kube.JobDefaults

	ctx  context.Context
	stop context.CancelCauseFunc
	wg   sync.WaitGroup

	mu        sync.Mutex
	runs      map[string]*active
	subs      map[string]map[chan struct{}]struct{}
	decisions map[string]chan decision
}

func NewEngine(repo *Repo, flags Flags, jobs kube.Jobs, now func() time.Time) *Engine {
	ctx, stop := context.WithCancelCause(context.Background())
	return &Engine{
		Tick:      2 * time.Second,
		repo:      repo,
		flags:     flags,
		jobs:      jobs,
		now:       now,
		client:    &http.Client{Timeout: 30 * time.Second},
		ctx:       ctx,
		stop:      stop,
		runs:      map[string]*active{},
		subs:      map[string]map[chan struct{}]struct{}{},
		decisions: map[string]chan decision{},
	}
}

func (e *Engine) Start(ctx context.Context) error {
	runs, err := e.repo.ActiveRuns(ctx)
	if err != nil {
		return err
	}
	for _, r := range runs {
		run, err := e.repo.GetRun(ctx, r.ID)
		if err != nil {
			return err
		}
		g, err := e.repo.GetVersion(ctx, run.PipelineID, run.Version)
		if err != nil {
			return err
		}
		e.launch(run, g)
	}
	return nil
}

func (e *Engine) Stop() {
	e.mu.Lock()
	e.stop(errStopped)
	e.mu.Unlock()
	e.wg.Wait()
}

func (e *Engine) StartRun(ctx context.Context, pipelineID string, version int, params map[string]string, a Actor) (Run, error) {
	return e.startRun(ctx, pipelineID, version, params, a, "", "")
}

func (e *Engine) startRun(ctx context.Context, pipelineID string, version int, given map[string]string, a Actor, parent, node string) (Run, error) {
	if version == 0 {
		p, err := e.repo.Get(ctx, pipelineID)
		if err != nil {
			return Run{}, err
		}
		version = p.Version
	}
	g, err := e.repo.GetVersion(ctx, pipelineID, version)
	if err != nil {
		return Run{}, err
	}
	params, err := Params(g, given)
	if err != nil {
		return Run{}, err
	}
	run, err := e.repo.CreateRun(ctx, Run{PipelineID: pipelineID, Version: version, ParentRunID: parent, ParentNode: node, Params: params, Actor: a.Name})
	if err != nil {
		return Run{}, err
	}
	if err := e.repo.Record(ctx, a, "run.started", run.ID, map[string]any{"pipeline": pipelineID, "version": version, "params": params}); err != nil {
		return Run{}, err
	}
	e.launch(run, g)
	return run, nil
}

func (e *Engine) Cancel(ctx context.Context, runID string, a Actor) error {
	e.mu.Lock()
	run, err := e.repo.GetRun(ctx, runID)
	if err == nil && final(StepState(run.Status)) {
		err = fmt.Errorf("%w: run %q is %s", store.ErrConflict, runID, run.Status)
	}
	if err == nil {
		err = e.repo.SetRun(ctx, runID, "cancelled", "cancelled by "+a.Name)
	}
	if err == nil {
		if act := e.runs[runID]; act != nil {
			act.cancelled = true
			act.cancel(errCancelled)
		}
	}
	e.mu.Unlock()
	if err != nil {
		return err
	}
	e.publish(runID)
	return e.repo.Record(ctx, a, "run.cancelled", runID, map[string]any{})
}

func (e *Engine) Decide(ctx context.Context, runID, nodeID string, approve bool, comment string, a Actor) error {
	if _, err := e.repo.GetRun(ctx, runID); err != nil {
		return err
	}
	key := runID + "/" + nodeID
	e.mu.Lock()
	ch := e.decisions[key]
	if act := e.runs[runID]; act == nil || act.cancelled {
		ch = nil
	}
	if ch != nil {
		delete(e.decisions, key)
		ch <- decision{approve, comment}
	}
	e.mu.Unlock()
	if ch == nil {
		return fmt.Errorf("%w: step %q of run %q does not wait for approval", store.ErrConflict, nodeID, runID)
	}
	typ := "step.approved"
	if !approve {
		typ = "step.rejected"
	}
	return e.repo.Record(ctx, a, typ, runID, map[string]any{"node": nodeID, "comment": comment})
}

func (e *Engine) awaitDecision(ctx context.Context, runID, nodeID string, waiting func()) (decision, error) {
	key := runID + "/" + nodeID
	ch := make(chan decision, 1)
	e.mu.Lock()
	e.decisions[key] = ch
	e.mu.Unlock()
	waiting()
	select {
	case d := <-ch:
		return d, nil
	case <-ctx.Done():
	}
	e.mu.Lock()
	if e.decisions[key] == ch {
		delete(e.decisions, key)
	}
	e.mu.Unlock()
	select {
	case d := <-ch:
		return d, nil
	default:
		return decision{}, ctx.Err()
	}
}

func (e *Engine) Subscribe(runID string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	e.mu.Lock()
	if e.subs[runID] == nil {
		e.subs[runID] = map[chan struct{}]struct{}{}
	}
	e.subs[runID][ch] = struct{}{}
	e.mu.Unlock()
	return ch, func() {
		e.mu.Lock()
		delete(e.subs[runID], ch)
		if len(e.subs[runID]) == 0 {
			delete(e.subs, runID)
		}
		e.mu.Unlock()
	}
}

func (e *Engine) publish(runID string) {
	e.mu.Lock()
	wakeAll(e.subs[runID])
	e.mu.Unlock()
}

func wakeAll(m map[chan struct{}]struct{}) {
	for ch := range m {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (e *Engine) launch(run Run, g Graph) {
	ctx, cancel := context.WithCancelCause(e.ctx)
	e.mu.Lock()
	if _, dup := e.runs[run.ID]; dup || e.ctx.Err() != nil {
		e.mu.Unlock()
		cancel(nil)
		return
	}
	act := &active{cancel: cancel}
	e.runs[run.ID] = act
	e.wg.Add(1)
	e.mu.Unlock()
	go func() {
		defer e.wg.Done()
		e.drive(ctx, act, run, g)
		e.mu.Lock()
		delete(e.runs, run.ID)
		e.mu.Unlock()
		cancel(nil)
	}()
}

func (e *Engine) put(s Step) {
	if err := e.repo.PutStep(context.Background(), s); err != nil {
		slog.Error("pipeline: store step", "run", s.RunID, "node", s.NodeID, "err", err)
	}
	e.publish(s.RunID)
}

func (e *Engine) setRun(act *active, runID, status, msg string) bool {
	e.mu.Lock()
	if act.cancelled {
		e.mu.Unlock()
		return false
	}
	err := e.repo.SetRun(context.Background(), runID, status, msg)
	e.mu.Unlock()
	if err != nil {
		slog.Error("pipeline: store run", "run", runID, "err", err)
	}
	e.publish(runID)
	return err == nil
}

func runStatus(states map[string]StepState) string {
	waiting := false
	for _, s := range states {
		if s == "running" {
			return "running"
		}
		waiting = waiting || s == "waiting"
	}
	if waiting {
		return "waiting"
	}
	return "running"
}

func (e *Engine) drive(ctx context.Context, act *active, run Run, g Graph) {
	nodes := map[string]Node{}
	for _, nd := range g.Nodes {
		nodes[nd.ID] = nd
	}
	states := map[string]StepState{}
	outputs := map[string]map[string]string{}
	errs := map[string]string{}
	upd := make(chan update)
	running := 0
	launch := func(nd Node, prev *Step) {
		running++
		go e.step(ctx, run, nd, prev, maps.Clone(outputs), upd)
	}
	for _, s := range run.Steps {
		states[s.NodeID] = s.Status
		if final(s.Status) {
			outputs[s.NodeID], errs[s.NodeID] = s.Output, s.Error
			continue
		}
		launch(nodes[s.NodeID], &s)
	}
	status := run.Status
	for {
		if ctx.Err() == nil {
			ready, skipped := Next(g, run.Params, states)
			for id, reason := range skipped {
				states[id] = "skipped"
				e.put(Step{RunID: run.ID, NodeID: id, Status: "skipped", Error: reason})
			}
			for _, id := range ready {
				states[id] = "running"
				launch(nodes[id], nil)
			}
			if len(skipped) > 0 {
				continue
			}
		}
		if running == 0 {
			break
		}
		if next := runStatus(states); next != status {
			e.setRun(act, run.ID, next, "")
			status = next
		}
		u := <-upd
		if u.stopped {
			running--
			continue
		}
		states[u.id] = u.status
		if u.final {
			running--
			outputs[u.id], errs[u.id] = u.output, u.err
		}
	}
	if ctx.Err() != nil {
		return
	}
	result, msg := "succeeded", ""
	for _, nd := range g.Nodes {
		if states[nd.ID] == "failed" && !rescued(g, nd.ID, run.Params) {
			result, msg = "failed", fmt.Sprintf("step %s: %s", nd.ID, errs[nd.ID])
			break
		}
	}
	if e.setRun(act, run.ID, result, msg) {
		if err := e.repo.Record(context.Background(), Actor{Name: run.Actor}, "run.finished", run.ID, map[string]any{"status": result}); err != nil {
			slog.Error("pipeline: record event", "run", run.ID, "err", err)
		}
	}
}

func rescued(g Graph, id string, params map[string]string) bool {
	for _, ed := range g.Edges {
		if ed.Source == id && ed.taken("failed", params) {
			return true
		}
	}
	return false
}

type stepRun struct {
	e    *Engine
	run  Run
	node Node
	st   Step
	upd  chan<- update
}

func (s *stepRun) wait() {
	if s.st.Status == "waiting" {
		return
	}
	s.st.Status = "waiting"
	s.e.put(s.st)
	s.upd <- update{id: s.node.ID, status: "waiting"}
}

func (s *stepRun) log(text string) {
	if err := s.e.repo.AppendLog(context.Background(), s.run.ID, s.node.ID, text); err != nil {
		slog.Error("pipeline: append log", "run", s.run.ID, "node", s.node.ID, "err", err)
	}
	s.e.publish(s.run.ID)
}

func (e *Engine) step(ctx context.Context, run Run, nd Node, prev *Step, outputs map[string]map[string]string, upd chan<- update) {
	s := &stepRun{e: e, run: run, node: nd, upd: upd}
	if prev != nil {
		s.st = *prev
	} else {
		now := e.now()
		s.st = Step{RunID: run.ID, NodeID: nd.ID, Status: "running", StartedAt: &now}
		e.put(s.st)
	}
	if s.st.StartedAt == nil {
		now := e.now()
		s.st.StartedAt = &now
	}
	out, err := e.exec(ctx, s, outputs)
	interrupted := ctx.Err() != nil && errors.Is(err, context.Canceled)
	if interrupted && errors.Is(context.Cause(ctx), errStopped) {
		upd <- update{id: nd.ID, stopped: true}
		return
	}
	now := e.now()
	s.st.FinishedAt, s.st.Output, s.st.Error = &now, out, ""
	switch {
	case err == nil:
		s.st.Status = "succeeded"
	case interrupted:
		s.st.Status, s.st.Error = "cancelled", "cancelled"
	default:
		s.st.Status, s.st.Error = "failed", err.Error()
	}
	e.put(s.st)
	upd <- update{id: nd.ID, status: s.st.Status, output: out, err: s.st.Error, final: true}
}
