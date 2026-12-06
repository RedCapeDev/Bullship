package pipeline

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/internal/kube"
	"github.com/bullship-industries/bullship/internal/store"
)

func TestExpand(t *testing.T) {
	v := Vars{Params: map[string]string{"tag": "v1"}, RunID: "r9"}
	for in, want := range map[string]string{
		"${param.tag}":              "v1",
		"a-${run.id}":               "a-r9",
		"$x":                        "$x",
		"${param.tag}-${param.tag}": "v1-v1",
	} {
		got, err := Expand(in, v)
		if err != nil || got != want {
			t.Errorf("Expand(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestExpandSteps(t *testing.T) {
	got, err := Expand("${steps.a.output.k}", Vars{Outputs: map[string]map[string]string{"a": {"k": "val"}}})
	if err != nil || got != "val" {
		t.Fatalf("got %q, %v", got, err)
	}
	got, err = Expand("${steps.a.output.k}", Vars{})
	if err != nil || got != "${steps.a.output.k}" {
		t.Fatalf("nil outputs: got %q, %v", got, err)
	}
}

func TestExpandUnknownVariable(t *testing.T) {
	v := Vars{Params: map[string]string{}, Outputs: map[string]map[string]string{}}
	for _, in := range []string{"${param.nope}", "${steps.zz.output.k}", "${foo}"} {
		_, err := Expand(in, v)
		if err == nil || !strings.Contains(err.Error(), in[2:len(in)-1]) {
			t.Errorf("Expand(%q) err = %v", in, err)
		}
	}
}

func TestExpandParams(t *testing.T) {
	out, err := ExpandParams(map[string]any{
		"a": "${param.t}", "n": 3, "l": []any{"x-${param.t}", true}, "m": map[string]any{"k": "${param.t}"},
	}, Vars{Params: map[string]string{"t": "v"}})
	if err != nil {
		t.Fatal(err)
	}
	if out["a"] != "v" || out["n"] != 3 || out["l"].([]any)[0] != "x-v" || out["l"].([]any)[1] != true || out["m"].(map[string]any)["k"] != "v" {
		t.Fatalf("got %v", out)
	}
}

func TestNextConditions(t *testing.T) {
	g := Graph{
		Nodes: []Node{n("start", "start", nil), n("a", "wait", nil), n("b", "wait", nil)},
		Edges: []Edge{
			{ID: "e1", Source: "start", Target: "a", When: &Cond{Param: "env", Op: "==", Value: "prod"}},
			{ID: "e2", Source: "start", Target: "b", When: &Cond{Param: "env", Op: "!=", Value: "prod"}},
		},
	}
	ready, skipped := Next(g, map[string]string{"env": "prod"}, map[string]StepState{"start": "succeeded"})
	if len(ready) != 1 || ready[0] != "a" {
		t.Fatalf("ready %v", ready)
	}
	if skipped["b"] != `edge e2: env != "prod" is false (env = "prod")` {
		t.Fatalf("skipped %v", skipped)
	}
	ready, _ = Next(g, nil, nil)
	if len(ready) != 1 || ready[0] != "start" {
		t.Fatalf("start ready %v", ready)
	}
}

func TestNextFailureEdge(t *testing.T) {
	g := Graph{
		Nodes: []Node{n("start", "start", nil), n("build", "wait", nil), n("notify", "wait", nil), n("deploy", "wait", nil)},
		Edges: []Edge{
			e("e1", "start", "build"),
			{ID: "e2", Source: "build", Target: "notify", On: "failure"},
			{ID: "e3", Source: "build", Target: "deploy", On: "success"},
		},
	}
	ready, skipped := Next(g, nil, map[string]StepState{"start": "succeeded", "build": "failed"})
	if len(ready) != 1 || ready[0] != "notify" {
		t.Fatalf("ready %v", ready)
	}
	if !strings.Contains(skipped["deploy"], "build failed") {
		t.Fatalf("skipped %v", skipped)
	}
}

func TestNextCancelledAndWaiting(t *testing.T) {
	g := Graph{
		Nodes: []Node{n("start", "start", nil), n("s", "wait", nil), n("c", "wait", nil), n("z", "wait", nil)},
		Edges: []Edge{
			e("e1", "start", "s"),
			{ID: "e2", Source: "start", Target: "c", On: "always"},
			{ID: "e3", Source: "s", Target: "z"},
		},
	}
	ready, skipped := Next(g, nil, map[string]StepState{"start": "cancelled"})
	if len(ready) != 1 || ready[0] != "c" || skipped["s"] == "" {
		t.Fatalf("ready %v skipped %v", ready, skipped)
	}
	ready, skipped = Next(g, nil, map[string]StepState{"start": "running"})
	if len(ready) != 0 || len(skipped) != 0 {
		t.Fatalf("not final: %v %v", ready, skipped)
	}
}

func TestPlanInlinesSubflow(t *testing.T) {
	child := Graph{
		Nodes: []Node{n("start", "start", map[string]any{"params": []any{map[string]any{"name": "tag", "default": "latest"}}}), n("helm", "helm", map[string]any{"release": "${param.tag}", "chart": "c", "namespace": "ns"})},
		Edges: []Edge{e("e1", "start", "helm")},
	}
	parent := Graph{
		Nodes: []Node{n("start", "start", nil), n("s", "subflow", map[string]any{"pipeline": "p2", "version": 1, "params": map[string]any{"tag": "${param.t}"}}), n("after", "wait", map[string]any{"seconds": 1})},
		Edges: []Edge{e("e1", "start", "s"), e("e2", "s", "after")},
	}
	lookup := func(id string, v int) (Graph, bool) { return child, id == "p2" && v == 1 }
	plan, err := Plan(parent, map[string]string{"t": "v7"}, lookup, kube.JobDefaults{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range plan {
		ids = append(ids, p.ID)
	}
	if got := strings.Join(ids, ","); got != "start,s,s/start,s/helm,after" {
		t.Fatalf("ids %s", got)
	}
	if plan[3].Parent != "s" || plan[3].Params["release"] != "v7" || !plan[3].WillRun {
		t.Fatalf("child %+v", plan[3])
	}
}

func TestPlanSkipsAndKeepsStepsLiteral(t *testing.T) {
	g := Graph{
		Nodes: []Node{n("start", "start", nil), n("a", "http", map[string]any{"url": "${steps.start.output.u}/${run.id}"}), n("b", "wait", nil)},
		Edges: []Edge{
			{ID: "e1", Source: "start", Target: "a", When: &Cond{Param: "env", Op: "==", Value: "prod"}},
			{ID: "e2", Source: "start", Target: "b", When: &Cond{Param: "env", Op: "!=", Value: "prod"}},
		},
	}
	plan, err := Plan(g, map[string]string{"env": "prod"}, nil, kube.JobDefaults{})
	if err != nil {
		t.Fatal(err)
	}
	if !plan[1].WillRun || plan[1].Params["url"] != "${steps.start.output.u}/${run.id}" || plan[2].WillRun || plan[2].Reason == "" {
		t.Fatalf("%+v", plan)
	}
}

func TestParams(t *testing.T) {
	g := Graph{Nodes: []Node{n("start", "start", map[string]any{"params": []any{
		map[string]any{"name": "env", "default": "dev"},
		map[string]any{"name": "tag"},
	}})}}
	got, err := Params(g, map[string]string{"tag": "v1"})
	if err != nil || got["env"] != "dev" || got["tag"] != "v1" {
		t.Fatalf("%v %v", got, err)
	}
	if _, err = Params(g, nil); !errors.Is(err, store.ErrInvalid) || !strings.Contains(err.Error(), "tag") {
		t.Fatalf("missing: %v", err)
	}
}

func TestParamsRejectsUnknown(t *testing.T) {
	g := Graph{Nodes: []Node{n("start", "start", nil)}}
	if _, err := Params(g, map[string]string{"x": "1"}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("err %v", err)
	}
}

func TestPlanKeepsScriptRaw(t *testing.T) {
	g := chain(Node{ID: "sh", Type: "script", Params: map[string]any{"script": "echo ${HOME} ${VAR:-x}", "image": "${param.img}"}})
	plan, err := Plan(g, map[string]string{"img": "alpine"}, nil, kube.JobDefaults{Namespace: "bs"})
	if err != nil {
		t.Fatal(err)
	}
	if p := plan[1]; p.Error != "" || p.Params["script"] != "echo ${HOME} ${VAR:-x}" || p.Params["image"] != "alpine" {
		t.Fatalf("%+v", p)
	}
}

func TestPlanShowsJob(t *testing.T) {
	g := chain(
		Node{ID: "helm", Type: "helm", Params: map[string]any{"release": "${param.tag}", "chart": "c"}},
		Node{ID: "sh", Type: "script", Params: map[string]any{"script": "echo $BS_PARAM_TAG"}},
		Node{ID: "bad", Type: "container", Params: map[string]any{"image": "i", "timeout": "soon"}},
		Node{ID: "w", Type: "wait", Params: map[string]any{"seconds": 1}},
	)
	plan, err := Plan(g, map[string]string{"tag": "v1"}, nil, kube.JobDefaults{Namespace: "bs", ServiceAccount: "sa"})
	if err != nil {
		t.Fatal(err)
	}
	h := plan[1].Job
	if h == nil || h.Image != "alpine/helm:3.19.0" || h.Namespace != "bs" || h.ServiceAccount != "sa" || !slices.Contains(h.Args, "v1") || h.Command[0] != "helm" {
		t.Fatalf("helm %+v", h)
	}
	s := plan[2].Job
	if s == nil || s.Args[0] != "echo $BS_PARAM_TAG" || s.Env["BS_PARAM_TAG"] != "v1" {
		t.Fatalf("script %+v", s)
	}
	if plan[3].Job != nil || !strings.Contains(plan[3].Error, "timeout") {
		t.Fatalf("bad %+v", plan[3])
	}
	if plan[0].Job != nil || plan[4].Job != nil {
		t.Fatalf("in-process job %+v %+v", plan[0].Job, plan[4].Job)
	}
}

func TestPlanSkippedContainerHasNoJob(t *testing.T) {
	g := Graph{
		Nodes: []Node{n("start", "start", nil), n("c", "container", map[string]any{"image": "i"})},
		Edges: []Edge{{ID: "e1", Source: "start", Target: "c", When: &Cond{Param: "env", Op: "==", Value: "prod"}}},
	}
	plan, err := Plan(g, map[string]string{"env": "dev"}, nil, kube.JobDefaults{Namespace: "bs"})
	if err != nil {
		t.Fatal(err)
	}
	if plan[1].WillRun || plan[1].Job != nil || plan[1].Reason != `edge e1: env == "prod" is false (env = "dev")` {
		t.Fatalf("%+v", plan[1])
	}
}

func TestPlanSubflowNumericParam(t *testing.T) {
	child := chain(n("h", "http", map[string]any{"url": "x/${param.n}"}))
	child.Nodes[0].Params = map[string]any{"params": []any{map[string]any{"name": "n", "default": "1"}}}
	parent := chain(n("s", "subflow", map[string]any{"pipeline": "p2", "version": 1, "params": map[string]any{"n": 2.0}}))
	lookup := func(id string, v int) (Graph, bool) { return child, true }
	plan, err := Plan(parent, nil, lookup, kube.JobDefaults{})
	if err != nil {
		t.Fatal(err)
	}
	if got := plan[len(plan)-1].Params["url"]; got != "x/2" {
		t.Fatalf("url %v", got)
	}
}

func TestPlanStepRefsResolvedAtRunTime(t *testing.T) {
	g := chain(
		Node{ID: "helm", Type: "helm", Params: map[string]any{"release": "${steps.build.output.name}", "chart": "c"}},
		Node{ID: "c", Type: "container", Params: map[string]any{"image": "i", "timeout": "${steps.build.output.t}"}},
		Node{ID: "bad", Type: "container", Params: map[string]any{"image": "${steps.build.output.i}", "timeout": "soon"}},
	)
	plan, err := Plan(g, nil, nil, kube.JobDefaults{Namespace: "bs"})
	if err != nil {
		t.Fatal(err)
	}
	if h := plan[1]; h.Error != "" || h.Job == nil || !slices.Contains(h.Job.Args, "${steps.build.output.name}") {
		t.Fatalf("helm %+v", h)
	}
	if c := plan[2]; c.Error != "" || c.Job == nil || c.Reason != "resolved at run time: timeout" {
		t.Fatalf("container %+v", c)
	}
	if b := plan[3]; !strings.Contains(b.Error, "timeout") {
		t.Fatalf("bad %+v", b)
	}
}
