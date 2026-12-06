package eval

import (
	"encoding/json"
	"testing"
)

func TestEvaluate(t *testing.T) {
	f := Flag{
		Enabled: true,
		Default: json.RawMessage(`false`),
		Rules: []Rule{{
			Conditions: []Condition{{"country", "in", []any{"PL", "DE"}}, {"age", "gt", 17.0}},
			Value:      json.RawMessage(`true`),
		}},
	}
	cases := []struct {
		ctx    map[string]any
		want   string
		reason string
	}{
		{map[string]any{"country": "PL", "age": 30.0}, "true", "rule:0"},
		{map[string]any{"country": "PL", "age": 10.0}, "false", "default"},
		{map[string]any{"country": "US", "age": 30.0}, "false", "default"},
		{map[string]any{}, "false", "default"},
	}
	for _, c := range cases {
		v, why := f.Evaluate(c.ctx)
		if string(v) != c.want || why != c.reason {
			t.Errorf("%v: got %s/%s want %s/%s", c.ctx, v, why, c.want, c.reason)
		}
	}
	f.Enabled = false
	if v, why := f.Evaluate(map[string]any{"country": "PL", "age": 30.0}); string(v) != "false" || why != "disabled" {
		t.Errorf("disabled flag: %s/%s", v, why)
	}
}

// A JSON array or object in the context or the rule must compare, not panic.
func TestEqualityOnArraysAndObjects(t *testing.T) {
	arr, obj := []any{"a", "b"}, map[string]any{"k": 1.0}
	ctx := map[string]any{"arr": []any{"a", "b"}, "obj": map[string]any{"k": 1.0}}
	for _, c := range []struct {
		cond Condition
		want bool
	}{
		{Condition{"arr", "eq", arr}, true},
		{Condition{"obj", "eq", obj}, true},
		{Condition{"arr", "neq", arr}, false},
		{Condition{"arr", "eq", "a"}, false},
		{Condition{"arr", "in", []any{arr}}, true},
		{Condition{"obj", "in", []any{arr}}, false},
	} {
		if got := c.cond.match(ctx); got != c.want {
			t.Errorf("%+v: got %v want %v", c.cond, got, c.want)
		}
	}
}
