package eval

import (
	"encoding/json"
	"math/rand/v2"
	"reflect"
	"strconv"
	"testing"
)

func TestExplainAgreesWithEvaluate(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	attrs := []string{"userId", "country", "age", "plan"}
	values := []any{"PL", "DE", "pro", "", "u1", 10.0, 30.0, true, nil, []any{"PL"}, map[string]any{"a": 1.0}}
	pick := func() any { return values[rng.IntN(len(values))] }
	ops := []string{"eq", "neq", "in", "contains", "gt", "lt", "unknown"}
	condition := func() Condition {
		c := Condition{Attr: attrs[rng.IntN(len(attrs))], Op: ops[rng.IntN(len(ops))], Value: pick()}
		if c.Op == "in" {
			c.Value = []any{pick(), pick(), pick()}
		}
		return c
	}
	conditions := func(n int) []Condition {
		var out []Condition
		for range rng.IntN(n) {
			out = append(out, condition())
		}
		return out
	}
	outcomes := map[string]int{}
	for i := range 10000 {
		key := "f" + strconv.Itoa(i)
		f := Flag{Key: key, Enabled: rng.IntN(8) != 0, Default: json.RawMessage(`"def"`)}
		for r := range rng.IntN(5) {
			rule := Rule{Conditions: conditions(3), Value: json.RawMessage(strconv.Itoa(r))}
			for range rng.IntN(3) {
				rule.Segments = append(rule.Segments, []string{"a", "b", "gone"}[rng.IntN(3)])
			}
			if rng.IntN(3) == 0 {
				rule.Rollout = &Rollout{Percent: float64(rng.IntN(10001)) / 100}
				if rng.IntN(2) == 0 {
					rule.Rollout.Stickiness = attrs[rng.IntN(len(attrs))]
				}
			}
			if rng.IntN(4) == 0 {
				rule.Value = nil
				rule.Variants = []Variant{{json.RawMessage(`"x"`), 400}, {json.RawMessage(`"y"`), 600}}
			}
			f.Rules = append(f.Rules, rule)
		}
		c := &Config{
			Flags:    map[string]Flag{key: f},
			Segments: map[string]Segment{"a": {Key: "a", Conditions: conditions(3)}, "b": {Key: "b", Conditions: conditions(2)}},
		}
		ctx := map[string]any{}
		for _, a := range attrs {
			if rng.IntN(3) != 0 {
				ctx[a] = pick()
			}
		}
		value, reason, ok := c.Evaluate(key, ctx)
		got, known := c.Explain(key, ctx)
		if string(got.Value) != string(value) || got.Reason != reason || known != ok || got.Enabled != f.Enabled {
			t.Fatalf("%d: explain %s %s, evaluate %s %s", i, got.Value, got.Reason, value, reason)
		}
		if len(got.Rules) != len(f.Rules) {
			t.Fatalf("%d: %d rules, want %d", i, len(got.Rules), len(f.Rules))
		}
		matched := 0
		for n, rule := range got.Rules {
			outcomes[rule.Outcome]++
			passed := len(rule.MissingSegments) == 0
			for _, cond := range rule.Conditions {
				passed = passed && cond.Matched
			}
			switch rule.Outcome {
			case OutcomeMatched:
				matched++
				prefix := "rule:" + strconv.Itoa(n)
				if !passed || reason != prefix && reason[:len(prefix)+1] != prefix+":" {
					t.Fatalf("%d: rule %d matched, reason %s, passed %v", i, n, reason, passed)
				}
			case OutcomeConditions:
				if passed {
					t.Fatalf("%d: rule %d failed conditions that all passed", i, n)
				}
			case OutcomeRollout:
				if !passed || rule.Rollout == nil {
					t.Fatalf("%d: rule %d: %+v", i, n, rule)
				}
				ro := rule.Rollout
				if ro.Limit != nil && *ro.Limit > 0 && !ro.Missing && *ro.Bucket < *ro.Limit && len(f.Rules[n].Variants) == 0 {
					t.Fatalf("%d: bucket %v under limit %v", i, *ro.Bucket, *ro.Limit)
				}
			}
			if !f.Enabled && rule.Outcome != OutcomeNotReached {
				t.Fatalf("%d: disabled flag reached rule %d", i, n)
			}
		}
		if (matched == 1) != (reason != "default" && reason != "disabled") || matched > 1 {
			t.Fatalf("%d: %d matched rules, reason %s", i, matched, reason)
		}
	}
	for _, o := range []string{OutcomeMatched, OutcomeConditions, OutcomeRollout, OutcomeNotReached} {
		if outcomes[o] < 200 {
			t.Errorf("outcome %s seen only %d times", o, outcomes[o])
		}
	}
}

func TestExplainDetails(t *testing.T) {
	c := &Config{
		Segments: map[string]Segment{"beta": {Key: "beta", Conditions: []Condition{{Attr: "plan", Op: "eq", Value: "pro"}}}},
		Flags: map[string]Flag{"f": {Key: "f", Enabled: true, Default: json.RawMessage(`false`), Rules: []Rule{
			{Conditions: []Condition{{Attr: "country", Op: "eq", Value: "PL"}}, Segments: []string{"beta", "gone"}},
			{Rollout: &Rollout{Percent: 50, Stickiness: "account"}},
			{Value: json.RawMessage(`true`)},
			{Value: json.RawMessage(`true`)},
		}}},
	}
	got, ok := c.Explain("f", map[string]any{"country": nil})
	if !ok || got.Reason != "rule:2" {
		t.Fatalf("%+v %v", got, ok)
	}
	want := []ConditionExplanation{
		{Attr: "country", Op: "eq", Expected: "PL"},
		{Attr: "plan", Op: "eq", Expected: "pro", Missing: true, Segment: "beta"},
	}
	first := got.Rules[0]
	if first.Outcome != OutcomeConditions || !reflect.DeepEqual(first.Conditions, want) || !reflect.DeepEqual(first.MissingSegments, []string{"gone"}) {
		t.Errorf("first rule: %+v", first)
	}
	second := got.Rules[1]
	if second.Outcome != OutcomeRollout || second.Rollout.Attr != "account" || !second.Rollout.Missing || second.Rollout.Bucket != nil || *second.Rollout.Limit != 50 {
		t.Errorf("second rule: %+v %+v", second, second.Rollout)
	}
	if got.Rules[2].Outcome != OutcomeMatched || got.Rules[3].Outcome != OutcomeNotReached {
		t.Errorf("%+v", got.Rules)
	}
	if _, ok := c.Explain("missing", nil); ok {
		t.Error("unknown flag reported ok")
	}
}
