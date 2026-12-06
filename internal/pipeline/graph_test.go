package pipeline

import (
	"errors"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/internal/store"
)

func n(id, typ string, params map[string]any) Node { return Node{ID: id, Type: typ, Params: params} }

func e(id, src, dst string) Edge { return Edge{ID: id, Source: src, Target: dst} }

func validGraph() Graph {
	return Graph{
		Nodes: []Node{
			n("s", "start", nil),
			n("h", "helm", map[string]any{"release": "r", "chart": "c", "namespace": "ns"}),
			n("p", "promote", map[string]any{"env": "prod", "version": "1"}),
		},
		Edges: []Edge{e("e1", "s", "h"), e("e2", "h", "p")},
	}
}

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name string
		mod  func(g *Graph)
		want string
	}{
		{"no start", func(g *Graph) { g.Nodes = g.Nodes[1:]; g.Edges = nil }, "no start block"},
		{"two starts", func(g *Graph) { g.Nodes = append(g.Nodes, n("s2", "start", nil)) }, "2 start blocks"},
		{"cycle", func(g *Graph) { g.Edges = append(g.Edges, e("e3", "p", "h")) }, "cycle"},
		{"unknown type", func(g *Graph) { g.Nodes = append(g.Nodes, n("x", "nope", nil)) }, `unknown block type "nope"`},
		{"missing param", func(g *Graph) {
			g.Nodes[1].Params = map[string]any{"chart": "c", "namespace": "ns"}
			g.Nodes[1].ID = "d"
			g.Edges = []Edge{e("e1", "s", "d"), e("e2", "d", "p")}
		}, `node "d": missing parameter "release"`},
		{"empty param", func(g *Graph) { g.Nodes[1].Params["release"] = "" }, `missing parameter "release"`},
		{"nil param", func(g *Graph) { g.Nodes[1].Params["release"] = nil }, `missing parameter "release"`},
		{"unknown target", func(g *Graph) { g.Edges[0].Target = "zz" }, `edge "e1": unknown target "zz"`},
		{"unknown source", func(g *Graph) { g.Edges[0].Source = "zz" }, `edge "e1": unknown source "zz"`},
		{"bad on", func(g *Graph) { g.Edges[0].On = "maybe" }, `edge "e1": on "maybe"`},
		{"bad op", func(g *Graph) { g.Edges[0].When = &Cond{Param: "a", Op: "<", Value: "1"} }, `edge "e1": op "<"`},
		{"duplicate id", func(g *Graph) { g.Nodes = append(g.Nodes, n("h", "wait", map[string]any{"seconds": 1})) }, `duplicate node id "h"`},
		{"invalid id", func(g *Graph) { g.Nodes = append(g.Nodes, n("Bad Id", "approval", nil)) }, "invalid node id"},
		{"empty edge id", func(g *Graph) { g.Edges[1].ID = "" }, "edge without an id"},
		{"duplicate edge id", func(g *Graph) { g.Edges[1].ID = "e1" }, `duplicate edge id "e1"`},
		{"start incoming", func(g *Graph) { g.Edges = append(g.Edges, e("e3", "h", "s")) }, "start"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := validGraph()
			c.mod(&g)
			err := g.Validate("self", nil)
			if !errors.Is(err, store.ErrInvalid) {
				t.Fatalf("want ErrInvalid, got %v", err)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want %q in %q", c.want, err)
			}
		})
	}
}

func TestValidateAccepts(t *testing.T) {
	g := validGraph()
	g.Edges[0].On = "always"
	g.Edges[1].When = &Cond{Param: "a", Op: "==", Value: "b"}
	if err := g.Validate("self", nil); err != nil {
		t.Fatal(err)
	}
	g.Nodes[1].Params["release"] = false
	if err := g.Validate("self", nil); err != nil {
		t.Fatalf("false counts as present: %v", err)
	}
}

func subflowGraph(target any, version any) Graph {
	return Graph{
		Nodes: []Node{n("s", "start", nil), n("f", "subflow", map[string]any{"pipeline": target, "version": version})},
		Edges: []Edge{e("e1", "s", "f")},
	}
}

func TestValidateRejectsSubflowCycle(t *testing.T) {
	graphs := map[string]Graph{"A": subflowGraph("B", 1), "B": subflowGraph("A", 1)}
	lookup := func(id string, v int) (Graph, bool) { g, ok := graphs[id]; return g, ok && v == 1 }

	err := graphs["A"].Validate("A", lookup)
	if !errors.Is(err, store.ErrInvalid) || !strings.Contains(err.Error(), "subflow cycle") {
		t.Fatalf("got %v", err)
	}
	self := subflowGraph("A", 1)
	err = self.Validate("A", lookup)
	if !errors.Is(err, store.ErrInvalid) || !strings.Contains(err.Error(), "subflow cycle") {
		t.Fatalf("self: got %v", err)
	}
}

func TestValidateSubflowParams(t *testing.T) {
	leaf := Graph{Nodes: []Node{n("s", "start", nil)}}
	lookup := func(id string, v int) (Graph, bool) { return leaf, id == "B" && v == 2 }
	if err := subflowGraph("B", float64(2)).Validate("A", lookup); err != nil {
		t.Fatal(err)
	}
	if err := subflowGraph("B", 2).Validate("A", lookup); err != nil {
		t.Fatal(err)
	}
	for name, g := range map[string]Graph{
		"unknown pipeline": subflowGraph("Z", 2),
		"unknown version":  subflowGraph("B", 3),
		"zero version":     subflowGraph("B", 0),
		"fraction":         subflowGraph("B", 1.5),
		"string version":   subflowGraph("B", "2"),
	} {
		if err := g.Validate("A", lookup); !errors.Is(err, store.ErrInvalid) {
			t.Fatalf("%s: got %v", name, err)
		}
	}
}
