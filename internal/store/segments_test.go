package store

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bullship-industries/bullship/eval"
)

func TestPutSegmentValidation(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f", Project: "default"}))
	mustNil(t, st.PutProject(bg, Project{Key: "other", Name: "Other"}))
	pro := []eval.Condition{{Attr: "plan", Op: "eq", Value: "pro"}}
	bad := map[string]SegmentDef{
		"no conditions":   {Key: "x", Name: "X"},
		"bad key":         {Key: "Bad Key", Name: "X", Conditions: pro},
		"unknown project": {Key: "x", Name: "X", Project: "nope", Conditions: pro},
		"empty attr":      {Key: "x", Name: "X", Conditions: []eval.Condition{{Op: "eq", Value: 1}}},
		"bad op":          {Key: "x", Name: "X", Conditions: []eval.Condition{{Attr: "plan", Op: "startswith", Value: "pro"}}},
		"bad regex":       {Key: "x", Name: "X", Conditions: []eval.Condition{{Attr: "plan", Op: "regex", Value: "("}}},
		"long regex":      {Key: "x", Name: "X", Conditions: []eval.Condition{{Attr: "plan", Op: "regex", Value: strings.Repeat("a", 257)}}},
		"bad version":     {Key: "x", Name: "X", Conditions: []eval.Condition{{Attr: "app", Op: "semver_gt", Value: "1.01.0"}}},
		"version number":  {Key: "x", Name: "X", Conditions: []eval.Condition{{Attr: "app", Op: "semver_gt", Value: 1.5}}},
	}
	for name, d := range bad {
		if err := st.PutSegment(bg, d); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	d := SegmentDef{Key: "beta", Name: "Beta", Conditions: pro}
	mustNil(t, st.PutSegment(bg, d))
	got := st.Segments()
	if len(got) != 1 || got[0].Key != "beta" {
		t.Fatalf("Segments() = %+v", got)
	}
}

func useSegment(keys ...string) State {
	return State{
		Enabled: true,
		Default: json.RawMessage(`false`),
		Rules:   []eval.Rule{{Segments: keys, Value: json.RawMessage(`true`)}},
	}
}

func TestSegmentUsageValidationAndDelete(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "f", Project: "default"}))
	mustNil(t, st.PutSegment(bg, SegmentDef{Key: "beta", Name: "Beta", Conditions: []eval.Condition{{Attr: "plan", Op: "eq", Value: "pro"}}}))
	mustNil(t, st.PutState(bg, "production", "f", useSegment("beta")))
	uses := st.SegmentUsage("beta")
	if len(uses) != 1 || uses[0].Flag != "f" || uses[0].Env != "production" || uses[0].Rule != 0 {
		t.Fatalf("usage = %+v", uses)
	}
	if err := st.DeleteSegment(bg, "beta"); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete used segment = %v, want conflict", err)
	}
	mustNil(t, st.PutState(bg, "production", "f", State{Enabled: true, Default: json.RawMessage(`false`)}))
	mustNil(t, st.DeleteSegment(bg, "beta"))
	if len(st.Segments()) != 0 {
		t.Fatalf("segment still exists: %+v", st.Segments())
	}
	if err := st.PutState(bg, "production", "f", useSegment("gone")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown segment state = %v, want invalid", err)
	}
}

func TestSegmentConfigPropagationAndProjectFiltering(t *testing.T) {
	st, _ := testStore(t)
	mustNil(t, st.PutProject(bg, Project{Key: "other", Name: "Other"}))
	mustNil(t, st.PutSegment(bg, SegmentDef{Key: "beta", Name: "Beta", Conditions: []eval.Condition{{Attr: "plan", Op: "eq", Value: "pro"}}}))
	mustNil(t, st.PutSegment(bg, SegmentDef{Key: "other-seg", Name: "Other", Project: "other", Conditions: []eval.Condition{{Attr: "team", Op: "eq", Value: "x"}}}))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "a", Project: "default"}))
	mustNil(t, st.PutFlag(bg, FlagDef{Key: "b", Project: "other"}))
	mustNil(t, st.PutState(bg, "production", "a", useSegment("beta")))
	mustNil(t, st.PutState(bg, "production", "b", useSegment("other-seg")))
	cfg, ok := st.Config("production", []string{"default"})
	if !ok {
		t.Fatal("default config missing")
	}
	if _, ok := cfg.Flags["b"]; ok {
		t.Fatal("project filtering leaked flag b")
	}
	if _, ok := cfg.Segments["other-seg"]; ok {
		t.Fatal("project filtering leaked segment other-seg")
	}
	if _, ok := cfg.Segments["beta"]; !ok {
		t.Fatal("default config lost referenced segment")
	}
	v, reason, ok := cfg.Evaluate("a", map[string]any{"plan": "pro"})
	if !ok || string(v) != "true" || reason != "rule:0" {
		t.Fatalf("segment evaluate = %s %s %v", v, reason, ok)
	}
}
