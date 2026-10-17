package main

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
