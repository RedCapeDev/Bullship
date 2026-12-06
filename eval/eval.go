package eval

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
)

type Condition struct {
	Attr  string `json:"attr"`
	Op    string `json:"op"` // eq, neq, in, contains, gt, lt
	Value any    `json:"value"`
}

type Rule struct {
	Conditions []Condition     `json:"conditions"` // AND
	Value      json.RawMessage `json:"value"`
}

type Flag struct {
	Key         string          `json:"key"`
	Description string          `json:"description"`
	Enabled     bool            `json:"enabled"`
	Default     json.RawMessage `json:"default"` // any JSON: bool, string, number, object
	Rules       []Rule          `json:"rules"`   // first match wins
}

func (c Condition) match(ctx map[string]any) bool {
	got, ok := ctx[c.Attr]
	if !ok {
		return false
	}
	// reflect.DeepEqual, not ==: comparing two JSON arrays or objects with == panics.
	switch c.Op {
	case "eq":
		return reflect.DeepEqual(got, c.Value)
	case "neq":
		return !reflect.DeepEqual(got, c.Value)
	case "in":
		list, _ := c.Value.([]any)
		for _, v := range list {
			if reflect.DeepEqual(v, got) {
				return true
			}
		}
	case "contains":
		g, ok1 := got.(string)
		v, ok2 := c.Value.(string)
		return ok1 && ok2 && strings.Contains(g, v)
	case "gt", "lt":
		g, ok1 := got.(float64)
		v, ok2 := c.Value.(float64)
		return ok1 && ok2 && (c.Op == "gt" && g > v || c.Op == "lt" && g < v)
	}
	return false
}

// Evaluate returns the value for ctx and why it was chosen.
// ponytail: no percentage rollouts / regex / semver ops yet; add as new Condition ops.
func (f Flag) Evaluate(ctx map[string]any) (json.RawMessage, string) {
	if !f.Enabled {
		return f.Default, "disabled"
	}
	for i, r := range f.Rules {
		all := true
		for _, c := range r.Conditions {
			if !c.match(ctx) {
				all = false
				break
			}
		}
		if all {
			return r.Value, "rule:" + strconv.Itoa(i)
		}
	}
	return f.Default, "default"
}
