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

func segCfg(rule Rule) *Config {
	return &Config{
		Segments: map[string]Segment{
			"beta": {Key: "beta", Conditions: []Condition{{Attr: "plan", Op: "eq", Value: "pro"}}},
			"eu":   {Key: "eu", Conditions: []Condition{{Attr: "country", Op: "in", Value: []any{"PL", "DE"}}}},
		},
		Flags: map[string]Flag{"f": {Key: "f", Enabled: true, Default: json.RawMessage("false"), Rules: []Rule{rule}}},
	}
}

func TestRuleSegmentsAreANDedWithOwnConditions(t *testing.T) {
	rule := Rule{
		Conditions: []Condition{{Attr: "id", Op: "neq", Value: "banned"}},
		Segments:   []string{"beta", "eu"},
		Value:      json.RawMessage("true"),
	}
	cases := []struct {
		name string
		ctx  map[string]any
		want string
		why  string
	}{
		{"all match", map[string]any{"id": "u1", "plan": "pro", "country": "PL"}, "true", "rule:0"},
		{"one segment fails", map[string]any{"id": "u1", "plan": "free", "country": "PL"}, "false", "default"},
		{"other segment fails", map[string]any{"id": "u1", "plan": "pro", "country": "US"}, "false", "default"},
		{"own condition fails", map[string]any{"id": "banned", "plan": "pro", "country": "PL"}, "false", "default"},
	}
	for _, c := range cases {
		v, why, ok := segCfg(rule).Evaluate("f", c.ctx)
		if !ok || string(v) != c.want || why != c.why {
			t.Errorf("%s: got %s %q %v, want %s %q", c.name, v, why, ok, c.want, c.why)
		}
	}
}

func TestUnknownSegmentFailsClosed(t *testing.T) {
	rule := Rule{Segments: []string{"gone"}, Value: json.RawMessage("true")}
	v, why, _ := segCfg(rule).Evaluate("f", map[string]any{"plan": "pro"})
	if string(v) != "false" || why != "default" {
		t.Fatalf("got %s %q, want false default", v, why)
	}
}

func TestConfigJSONCarriesSegments(t *testing.T) {
	b, _ := json.Marshal(segCfg(Rule{Segments: []string{"beta"}, Value: json.RawMessage("true")}))
	var back Config
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Segments["beta"].Conditions) != 1 || back.Flags["f"].Rules[0].Segments[0] != "beta" {
		t.Fatalf("round trip lost segments: %s", b)
	}
}
