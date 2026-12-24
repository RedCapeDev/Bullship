package eval

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func experimentConfig(e *Experiment) *Config {
	split := []Variant{{Value: json.RawMessage(`"a"`), Weight: 300}, {Value: json.RawMessage(`"b"`), Weight: 700}}
	return &Config{Flags: map[string]Flag{"f": {
		Key: "f", Enabled: true, Default: json.RawMessage(`"off"`), Experiment: e,
		Rules: []Rule{
			{Conditions: []Condition{{Attr: "staff", Op: "eq", Value: true}}, Variants: split},
			{Rollout: &Rollout{Percent: 60, Stickiness: "account"}, Variants: split},
		},
	}}}
}

func TestEvaluateAssignedAgreesWithEvaluate(t *testing.T) {
	plain := experimentConfig(nil)
	marked := experimentConfig(&Experiment{Key: "e", Rule: 1, UnitAttr: "account", Metrics: []string{"buy"}})
	assigned := 0
	for i := range 10000 {
		ctx := map[string]any{"account": float64(i), "userId": "u" + strconv.Itoa(i), "staff": i%10 == 0}
		value, reason, ok := plain.Evaluate("f", ctx)
		got, why, a, known := marked.EvaluateAssigned("f", ctx)
		if string(got) != string(value) || why != reason || known != ok {
			t.Fatalf("%v: %s %s, want %s %s", ctx, got, why, value, reason)
		}
		if (a != nil) != strings.HasPrefix(reason, "rule:1:variant:") {
			t.Fatalf("%v: reason %s with assignment %+v", ctx, reason, a)
		}
		if a == nil {
			continue
		}
		assigned++
		variant, ok := marked.Flags["f"].VariantFor(1, a.Unit)
		if !ok || variant != a.Variant || a.Unit != strconv.Itoa(i) || a.Experiment != "e" || !strings.HasSuffix(reason, strconv.Itoa(a.Variant)) {
			t.Fatalf("%v: assignment %+v, recomputed %d, reason %s", ctx, a, variant, reason)
		}
	}
	if assigned < 5000 || assigned > 5800 {
		t.Fatalf("assigned = %d, want about 5400", assigned)
	}
}

func TestEvaluateAssignedWithoutAssignment(t *testing.T) {
	c := experimentConfig(&Experiment{Key: "e", Rule: 1, UnitAttr: "account"})
	if _, reason, a, ok := c.EvaluateAssigned("f", map[string]any{}); a != nil || !ok || reason != "default" {
		t.Errorf("no unit: %s %+v %v", reason, a, ok)
	}
	if _, _, a, ok := c.EvaluateAssigned("missing", nil); a != nil || ok {
		t.Errorf("unknown flag: %+v %v", a, ok)
	}
	f := c.Flags["f"]
	f.Enabled = false
	c.Flags["f"] = f
	if _, reason, a, _ := c.EvaluateAssigned("f", map[string]any{"account": "1"}); a != nil || reason != "disabled" {
		t.Errorf("disabled: %s %+v", reason, a)
	}
	for _, rule := range []int{-1, 2} {
		if _, ok := f.VariantFor(rule, "1"); ok {
			t.Errorf("rule %d gave a variant", rule)
		}
	}
	if _, ok := f.VariantFor(1, ""); ok {
		t.Error("an empty unit gave a variant")
	}
}

func TestFlagWithoutExperimentKeepsItsJSON(t *testing.T) {
	b, err := json.Marshal(experimentConfig(nil))
	if err != nil || strings.Contains(string(b), "experiment") {
		t.Fatalf("%s %v", b, err)
	}
}
