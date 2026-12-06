package pipeline

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/bullship-industries/bullship/internal/store"
)

type Graph struct {
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`
}

type Node struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Label    string         `json:"label"`
	Params   map[string]any `json:"params"`
	Position struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	} `json:"position"`
}

type Edge struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Target string `json:"target"`
	On     string `json:"on"`
	When   *Cond  `json:"when,omitempty"`
}

type Cond struct {
	Param string `json:"param"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

type Lookup func(pipelineID string, version int) (Graph, bool)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", store.ErrInvalid, fmt.Sprintf(format, a...))
}

func (g Graph) Validate(selfID string, lookup Lookup) error {
	ids := map[string]Node{}
	starts := 0
	for _, nd := range g.Nodes {
		if !store.ValidKey(nd.ID) {
			return invalid("invalid node id %q", nd.ID)
		}
		if _, dup := ids[nd.ID]; dup {
			return invalid("duplicate node id %q", nd.ID)
		}
		ids[nd.ID] = nd
		spec, ok := Blocks[nd.Type]
		if !ok {
			return invalid("node %q: unknown block type %q", nd.ID, nd.Type)
		}
		for _, p := range spec.Required {
			if v, ok := nd.Params[p]; !ok || v == nil || v == "" {
				return invalid("node %q: missing parameter %q", nd.ID, p)
			}
		}
		if nd.Type == "start" {
			starts++
		}
	}
	switch {
	case starts == 0:
		return invalid("no start block")
	case starts > 1:
		return invalid("%d start blocks", starts)
	}

	indeg := map[string]int{}
	next := map[string][]string{}
	edgeIDs := map[string]bool{}
	for _, ed := range g.Edges {
		if ed.ID == "" {
			return invalid("edge without an id")
		}
		if edgeIDs[ed.ID] {
			return invalid("duplicate edge id %q", ed.ID)
		}
		edgeIDs[ed.ID] = true
		if _, ok := ids[ed.Source]; !ok {
			return invalid("edge %q: unknown source %q", ed.ID, ed.Source)
		}
		if _, ok := ids[ed.Target]; !ok {
			return invalid("edge %q: unknown target %q", ed.ID, ed.Target)
		}
		switch ed.On {
		case "", "success", "failure", "always":
		default:
			return invalid("edge %q: on %q", ed.ID, ed.On)
		}
		if ed.When != nil && ed.When.Op != "==" && ed.When.Op != "!=" {
			return invalid("edge %q: op %q", ed.ID, ed.When.Op)
		}
		if ids[ed.Target].Type == "start" {
			return invalid("edge %q: start block has an incoming edge", ed.ID)
		}
		indeg[ed.Target]++
		next[ed.Source] = append(next[ed.Source], ed.Target)
	}

	var queue []string
	for id := range ids {
		if indeg[id] == 0 {
			queue = append(queue, id)
		}
	}
	seen := 0
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		seen++
		for _, t := range next[id] {
			if indeg[t]--; indeg[t] == 0 {
				queue = append(queue, t)
			}
		}
	}
	if seen != len(ids) {
		return invalid("graph has a cycle")
	}

	return g.checkSubflows(selfID, lookup, map[subRef]bool{})
}

type subRef struct {
	pipeline string
	version  int
}

func (g Graph) checkSubflows(selfID string, lookup Lookup, stack map[subRef]bool) error {
	for _, nd := range g.Nodes {
		if nd.Type != "subflow" {
			continue
		}
		pipe, _ := nd.Params["pipeline"].(string)
		ver, ok := positiveInt(nd.Params["version"])
		if !ok {
			return invalid("node %q: version must be a positive integer", nd.ID)
		}
		ref := subRef{pipe, ver}
		if pipe == selfID || stack[ref] {
			return invalid("subflow cycle through pipeline %q", pipe)
		}
		var child Graph
		if lookup != nil {
			child, ok = lookup(pipe, ver)
		} else {
			ok = false
		}
		if !ok {
			return invalid("node %q: subflow %q version %d not found", nd.ID, pipe, ver)
		}
		stack[ref] = true
		err := child.checkSubflows(selfID, lookup, stack)
		delete(stack, ref)
		if err != nil {
			return err
		}
	}
	return nil
}

func positiveInt(v any) (int, bool) {
	var f float64
	switch x := v.(type) {
	case int:
		f = float64(x)
	case float64:
		f = x
	case json.Number:
		var err error
		if f, err = x.Float64(); err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	if f < 1 || f != math.Trunc(f) || f > math.MaxInt32 {
		return 0, false
	}
	return int(f), true
}
