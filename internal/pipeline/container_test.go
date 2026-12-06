package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bullship-industries/bullship/internal/kube"
	"github.com/bullship-industries/bullship/internal/store"
)

type fakeJobs struct {
	mu      sync.Mutex
	jobs    map[string]kube.JobSpec
	creates int
	deletes []string
	status  kube.JobStatus
	log     string
	errs    int
}

func (f *fakeJobs) Create(_ context.Context, j kube.JobSpec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates++
	if _, exists := f.jobs[j.Namespace+"/"+j.Name]; !exists {
		f.jobs[j.Namespace+"/"+j.Name] = j
	}
	return nil
}

func (f *fakeJobs) Status(_ context.Context, ns, name string) (kube.JobStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.errs > 0 {
		f.errs--
		return kube.JobStatus{}, errors.New("api unavailable")
	}
	if _, ok := f.jobs[ns+"/"+name]; !ok {
		return kube.JobStatus{}, fmt.Errorf("%w: job", store.ErrNotFound)
	}
	return f.status, nil
}

func (f *fakeJobs) Logs(context.Context, string, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.log, nil
}

func (f *fakeJobs) Delete(_ context.Context, ns, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, ns+"/"+name)
	return nil
}

func (f *fakeJobs) set(st kube.JobStatus, log string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.log = st, log
}

func (f *fakeJobs) snapshot() (map[string]kube.JobSpec, int, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	jobs := map[string]kube.JobSpec{}
	for k, v := range f.jobs {
		jobs[k] = v
	}
	return jobs, f.creates, append([]string(nil), f.deletes...)
}

func kubeEngine(t *testing.T, r *Repo, jobs *fakeJobs) *Engine {
	t.Helper()
	e := NewEngine(r, &fakeFlags{states: map[string]store.State{}}, jobs, time.Now)
	e.Tick = 10 * time.Millisecond
	e.SetJobDefaults(kube.JobDefaults{Namespace: "bs", ServiceAccount: "runner"})
	t.Cleanup(e.Stop)
	return e
}

func newFakeJobs() *fakeJobs { return &fakeJobs{jobs: map[string]kube.JobSpec{}} }

func helmGraph() Graph {
	return chain(Node{ID: "deploy", Type: "helm", Params: map[string]any{"release": "web", "chart": "oci://charts/web", "namespace": "ci"}})
}

func waitCreated(t *testing.T, jobs *fakeJobs) {
	t.Helper()
	eventually(t, "job created", func() bool {
		_, n, _ := jobs.snapshot()
		return n > 0
	})
}

func TestContainerStepRuns(t *testing.T) {
	r := engineRepo(t)
	jobs := newFakeJobs()
	jobs.set(kube.JobStatus{Done: true}, "deploying\n::output digest=sha256:x\n")
	e := kubeEngine(t, r, jobs)
	run := start(t, e, create(t, r, helmGraph()).ID, nil)
	done := waitRun(t, r, run.ID, "succeeded")
	name := kube.JobName(run.ID, "deploy")
	created, _, _ := jobs.snapshot()
	j, ok := created["ci/"+name]
	if !ok || len(created) != 1 || j.ServiceAccount != "runner" {
		t.Fatalf("jobs %+v", created)
	}
	s := stepOf(done, "deploy")
	if s.Status != "succeeded" || s.JobName != name || s.Output["digest"] != "sha256:x" {
		t.Fatalf("step %+v", s)
	}
	log, err := r.StepLog(context.Background(), run.ID, "deploy")
	if err != nil || !strings.Contains(log, "deploying") {
		t.Fatalf("log %q %v", log, err)
	}
}

func TestContainerStepFails(t *testing.T) {
	r := engineRepo(t)
	jobs := newFakeJobs()
	jobs.set(kube.JobStatus{Done: true, Failed: true, Message: "BackoffLimitExceeded"}, "")
	e := kubeEngine(t, r, jobs)
	done := waitRun(t, r, start(t, e, create(t, r, helmGraph()).ID, nil).ID, "failed")
	if s := stepOf(done, "deploy"); s.Status != "failed" || !strings.Contains(s.Error, "BackoffLimitExceeded") {
		t.Fatalf("step %+v", s)
	}
}

func TestContainerStepReattaches(t *testing.T) {
	ctx := context.Background()
	r := engineRepo(t)
	jobs := newFakeJobs()
	e := kubeEngine(t, r, jobs)
	run := start(t, e, create(t, r, helmGraph()).ID, nil)
	waitCreated(t, jobs)
	e.Stop()

	e2 := kubeEngine(t, r, jobs)
	if err := e2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	jobs.set(kube.JobStatus{Done: true}, "::output digest=sha256:y\n")
	done := waitRun(t, r, run.ID, "succeeded")
	created, creates, deleted := jobs.snapshot()
	if len(created) != 1 || creates != 1 || len(deleted) != 0 {
		t.Fatalf("jobs %+v creates %d deleted %v", created, creates, deleted)
	}
	if s := stepOf(done, "deploy"); s.Output["digest"] != "sha256:y" {
		t.Fatalf("step %+v", s)
	}
}

func TestContainerCancelDeletesJob(t *testing.T) {
	r := engineRepo(t)
	jobs := newFakeJobs()
	e := kubeEngine(t, r, jobs)
	run := start(t, e, create(t, r, helmGraph()).ID, nil)
	waitCreated(t, jobs)
	if err := e.Cancel(context.Background(), run.ID, tester); err != nil {
		t.Fatal(err)
	}
	waitStep(t, r, run.ID, "deploy", "cancelled")
	if _, _, deleted := jobs.snapshot(); len(deleted) != 1 || deleted[0] != "ci/"+kube.JobName(run.ID, "deploy") {
		t.Fatalf("deleted %v", deleted)
	}
}

func TestContainerStopKeepsJob(t *testing.T) {
	r := engineRepo(t)
	jobs := newFakeJobs()
	e := kubeEngine(t, r, jobs)
	run := start(t, e, create(t, r, helmGraph()).ID, nil)
	waitCreated(t, jobs)
	e.Stop()
	if _, _, deleted := jobs.snapshot(); len(deleted) != 0 {
		t.Fatalf("deleted %v", deleted)
	}
	after, _ := r.GetRun(context.Background(), run.ID)
	if s := stepOf(after, "deploy"); s.Status != "running" || s.JobName != kube.JobName(run.ID, "deploy") {
		t.Fatalf("step %+v", s)
	}
}

func TestNoKube(t *testing.T) {
	e, r, _ := setup(t)
	p := create(t, r, chain(Node{ID: "c", Type: "container", Params: map[string]any{"image": "busybox"}}))
	done := waitRun(t, r, start(t, e, p.ID, nil).ID, "failed")
	if s := stepOf(done, "c"); s.Error != "kubernetes not configured" {
		t.Fatalf("step %+v", s)
	}
}

func TestScriptParamsAsEnv(t *testing.T) {
	r := engineRepo(t)
	jobs := newFakeJobs()
	jobs.set(kube.JobStatus{Done: true}, "")
	e := kubeEngine(t, r, jobs)
	g := declare(chain(Node{ID: "sh", Type: "script", Params: map[string]any{"script": "echo ${param.x} ${HOME} ${VAR:-x} $BS_PARAM_MY_TAG"}}),
		map[string]any{"name": "x"}, map[string]any{"name": "my-tag"})
	run := start(t, e, create(t, r, g).ID, map[string]string{"x": "$(reboot)", "my-tag": "v1"})
	waitRun(t, r, run.ID, "succeeded")
	created, _, _ := jobs.snapshot()
	j := created["bs/"+kube.JobName(run.ID, "sh")]
	if len(j.Args) != 1 || j.Args[0] != "echo ${param.x} ${HOME} ${VAR:-x} $BS_PARAM_MY_TAG" {
		t.Fatalf("args %q", j.Args)
	}
	if j.Env["BS_PARAM_X"] != "$(reboot)" || j.Env["BS_PARAM_MY_TAG"] != "v1" {
		t.Fatalf("env %+v", j.Env)
	}
}

func TestContainerResumeJobGone(t *testing.T) {
	ctx := context.Background()
	r := engineRepo(t)
	e := kubeEngine(t, r, newFakeJobs())
	run := start(t, e, create(t, r, helmGraph()).ID, nil)
	waitStep(t, r, run.ID, "deploy", "running")
	eventually(t, "job name stored", func() bool {
		cur, _ := r.GetRun(ctx, run.ID)
		return stepOf(cur, "deploy").JobName != ""
	})
	e.Stop()

	empty := newFakeJobs()
	e2 := kubeEngine(t, r, empty)
	if err := e2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	done := waitRun(t, r, run.ID, "failed")
	if s := stepOf(done, "deploy"); s.Error != "job gone while engine was down" {
		t.Fatalf("step %+v", s)
	}
	if _, creates, _ := empty.snapshot(); creates != 0 {
		t.Fatalf("creates %d", creates)
	}
}

func TestContainerToleratesAPIErrors(t *testing.T) {
	r := engineRepo(t)
	jobs := newFakeJobs()
	jobs.set(kube.JobStatus{Done: true}, "")
	jobs.errs = 3
	e := kubeEngine(t, r, jobs)
	waitRun(t, r, start(t, e, create(t, r, helmGraph()).ID, nil).ID, "succeeded")
}

func TestContainerFailsAfterAPIErrors(t *testing.T) {
	r := engineRepo(t)
	jobs := newFakeJobs()
	jobs.errs = 6
	e := kubeEngine(t, r, jobs)
	run := start(t, e, create(t, r, helmGraph()).ID, nil)
	done := waitRun(t, r, run.ID, "failed")
	if s := stepOf(done, "deploy"); !strings.Contains(s.Error, "api unavailable") {
		t.Fatalf("step %+v", s)
	}
	if _, _, deleted := jobs.snapshot(); len(deleted) != 1 || deleted[0] != "ci/"+kube.JobName(run.ID, "deploy") {
		t.Fatalf("deleted %v", deleted)
	}
}

func TestScriptParamCollision(t *testing.T) {
	r := engineRepo(t)
	e := kubeEngine(t, r, newFakeJobs())
	g := declare(chain(Node{ID: "sh", Type: "script", Params: map[string]any{"script": "true"}}),
		map[string]any{"name": "my-tag"}, map[string]any{"name": "MY_TAG"})
	done := waitRun(t, r, start(t, e, create(t, r, g).ID, map[string]string{"my-tag": "a", "MY_TAG": "b"}).ID, "failed")
	if s := stepOf(done, "sh"); !strings.Contains(s.Error, `"MY_TAG"`) || !strings.Contains(s.Error, `"my-tag"`) {
		t.Fatalf("step %+v", s)
	}
}
