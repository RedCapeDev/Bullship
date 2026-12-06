package pipeline

import (
	"fmt"
	"maps"
	"strings"

	"github.com/bullship-industries/bullship/internal/kube"
)

type StepState string

type PlanNode struct {
	ID      string         `json:"id"`
	Type    string         `json:"type"`
	Label   string         `json:"label"`
	Params  map[string]any `json:"params"`
	WillRun bool           `json:"will_run"`
	Reason  string         `json:"reason"`
	Error   string         `json:"error"`
	Parent  string         `json:"parent"`
	Job     *PlanJob       `json:"job,omitempty"`
}

type PlanJob struct {
	Image          string            `json:"image"`
	Command        []string          `json:"command"`
	Args           []string          `json:"args"`
	Env            map[string]string `json:"env"`
	Namespace      string            `json:"namespace"`
	ServiceAccount string            `json:"service_account"`
}

func final(s StepState) bool {
	return s == "succeeded" || s == "failed" || s == "skipped" || s == "cancelled"
}

func (e Edge) taken(src StepState, params map[string]string) bool {
	ok := false
	switch e.On {
	case "", "success":
		ok = src == "succeeded"
	case "failure":
		ok = src == "failed"
	case "always":
		ok = src == "succeeded" || src == "failed" || src == "cancelled"
	}
	return ok && e.whenHolds(params)
}

func (e Edge) whenHolds(params map[string]string) bool {
	if e.When == nil {
		return true
	}
	return (params[e.When.Param] == e.When.Value) == (e.When.Op == "==")
}

func Next(g Graph, params map[string]string, states map[string]StepState) (ready []string, skipped map[string]string) {
	skipped = map[string]string{}
	incoming := map[string][]Edge{}
	for _, ed := range g.Edges {
		incoming[ed.Target] = append(incoming[ed.Target], ed)
	}
	for _, nd := range g.Nodes {
		if _, has := states[nd.ID]; has {
			continue
		}
		edges := incoming[nd.ID]
		if nd.Type == "start" {
			ready = append(ready, nd.ID)
			continue
		}
		if len(edges) == 0 {
			skipped[nd.ID] = "no incoming edge"
			continue
		}
		decided, taken := true, false
		reason := ""
		for _, ed := range edges {
			src := states[ed.Source]
			if !final(src) {
				decided = false
				break
			}
			if ed.taken(src, params) {
				taken = true
			} else if src != "skipped" && !ed.whenHolds(params) {
				w := ed.When
				reason = fmt.Sprintf("edge %s: %s %s %q is false (%s = %q)", ed.ID, w.Param, w.Op, w.Value, w.Param, params[w.Param])
			} else if reason == "" {
				reason = fmt.Sprintf("no taken edge: %s %s", ed.Source, src)
			}
		}
		switch {
		case !decided:
		case taken:
			ready = append(ready, nd.ID)
		default:
			skipped[nd.ID] = reason
		}
	}
	return ready, skipped
}

func Params(g Graph, given map[string]string) (map[string]string, error) {
	var start *Node
	for i := range g.Nodes {
		if g.Nodes[i].Type == "start" {
			start = &g.Nodes[i]
		}
	}
	if start == nil {
		return nil, invalid("no start block")
	}
	out := map[string]string{}
	declared, _ := start.Params["params"].([]any)
	for _, d := range declared {
		m, _ := d.(map[string]any)
		name, _ := m["name"].(string)
		if name == "" {
			return nil, invalid("start parameter without a name")
		}
		if val, ok := given[name]; ok {
			out[name] = val
		} else if def, ok := m["default"].(string); ok {
			out[name] = def
		} else {
			return nil, invalid("parameter %q has no value", name)
		}
	}
	for k := range given {
		if _, ok := out[k]; !ok {
			return nil, invalid("unknown parameter %q", k)
		}
	}
	return out, nil
}

func Plan(g Graph, params map[string]string, lookup Lookup, d kube.JobDefaults) ([]PlanNode, error) {
	states := map[string]StepState{}
	reasons := map[string]string{}
	for {
		ready, skipped := Next(g, params, states)
		if len(ready) == 0 && len(skipped) == 0 {
			break
		}
		for _, id := range ready {
			states[id] = "succeeded"
		}
		for id, r := range skipped {
			states[id] = "skipped"
			reasons[id] = r
		}
	}
	vars := Vars{Params: params, RunID: "${run.id}"}
	var plan []PlanNode
	for _, nd := range topoOrder(g) {
		if states[nd.ID] == "" {
			return nil, invalid("node %q is not reachable in a plan", nd.ID)
		}
		pn := PlanNode{ID: nd.ID, Type: nd.Type, Label: nd.Label, Params: nd.Params, WillRun: states[nd.ID] == "succeeded", Reason: reasons[nd.ID]}
		var children []PlanNode
		if pn.WillRun {
			var err error
			if pn.Params, err = expandNode(nd, vars); err != nil {
				pn.Params, pn.Error = nd.Params, err.Error()
			} else if nd.Type == "subflow" {
				children, err = planSubflow(pn.Params, lookup, d)
				if err != nil {
					pn.Error = err.Error()
				}
			} else if Blocks[nd.Type].Kind == Container {
				if pn.Job, pn.Reason, err = planJob(nd, pn.Params, params, d); err != nil {
					pn.Error = err.Error()
				}
			}
		}
		plan = append(plan, pn)
		for _, c := range children {
			c.ID = nd.ID + "/" + c.ID
			if c.Parent == "" {
				c.Parent = nd.ID
			} else {
				c.Parent = nd.ID + "/" + c.Parent
			}
			plan = append(plan, c)
		}
	}
	return plan, nil
}

func planJob(nd Node, p map[string]any, params map[string]string, d kube.JobDefaults) (*PlanJob, string, error) {
	j, err := kube.Spec(nd.Type, p, "${run.id}", nd.ID, d)
	note := ""
	if t, ok := p["timeout"].(string); err != nil && ok && strings.Contains(t, "${steps.") {
		known := maps.Clone(p)
		delete(known, "timeout")
		if j, err = kube.Spec(nd.Type, known, "${run.id}", nd.ID, d); err == nil {
			note = "resolved at run time: timeout"
		}
	}
	if err != nil {
		return nil, "", err
	}
	if nd.Type == "script" {
		if err := paramEnv(j.Env, params); err != nil {
			return nil, "", err
		}
	}
	return &PlanJob{Image: j.Image, Command: j.Command, Args: j.Args, Env: j.Env, Namespace: j.Namespace, ServiceAccount: j.ServiceAccount}, note, nil
}

func planSubflow(p map[string]any, lookup Lookup, d kube.JobDefaults) ([]PlanNode, error) {
	pipe, _ := p["pipeline"].(string)
	ver, ok := positiveInt(p["version"])
	if !ok || lookup == nil {
		return nil, invalid("subflow %q version not found", pipe)
	}
	child, ok := lookup(pipe, ver)
	if !ok {
		return nil, invalid("subflow %q version %d not found", pipe, ver)
	}
	given := map[string]string{}
	raw, _ := p["params"].(map[string]any)
	for k, v := range raw {
		given[k] = str(v)
	}
	resolved, err := Params(child, given)
	if err != nil {
		return nil, err
	}
	return Plan(child, resolved, lookup, d)
}

func topoOrder(g Graph) []Node {
	indeg := map[string]int{}
	next := map[string][]string{}
	for _, ed := range g.Edges {
		indeg[ed.Target]++
		next[ed.Source] = append(next[ed.Source], ed.Target)
	}
	byID := map[string]Node{}
	var queue []string
	for _, nd := range g.Nodes {
		byID[nd.ID] = nd
		if indeg[nd.ID] == 0 {
			queue = append(queue, nd.ID)
		}
	}
	var out []Node
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		out = append(out, byID[id])
		for _, t := range next[id] {
			if indeg[t]--; indeg[t] == 0 {
				queue = append(queue, t)
			}
		}
	}
	return out
}
