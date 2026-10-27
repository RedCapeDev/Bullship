package eval

import (
	"encoding/json"
	"testing"
)

func testConfig() *Config {
	return &Config{Version: 3, Flags: map[string]Flag{
		"f": {Key: "f", Enabled: true, Default: json.RawMessage(`false`), Rules: []Rule{{
			Conditions: []Condition{{Attr: "country", Op: "in", Value: []any{"PL"}}},
			Value:      json.RawMessage(`true`)}}},
		"off": {Key: "off", Default: json.RawMessage(`"x"`)},
	}}
}

func TestConfigEvaluate(t *testing.T) {
	c := testConfig()
	v, reason, ok := c.Evaluate("f", map[string]any{"country": "PL"})
	if string(v) != "true" || reason != "rule:0" || !ok {
		t.Fatalf("%s %s %v", v, reason, ok)
	}
	if v, reason, _ := c.Evaluate("off", nil); string(v) != `"x"` || reason != "disabled" {
		t.Fatalf("%s %s", v, reason)
	}
	if _, _, ok := c.Evaluate("missing", nil); ok {
		t.Fatal("unknown flag reported ok")
	}
}

func TestConfigEvaluateAllAndJSONRoundTrip(t *testing.T) {
	b, _ := json.Marshal(testConfig())
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	got := c.EvaluateAll(map[string]any{"country": "PL"})
	if string(got["f"]) != "true" || string(got["off"]) != `"x"` || len(got) != 2 {
		t.Fatalf("%v", got)
	}
	if c.Version != 3 {
		t.Fatalf("version %d", c.Version)
	}
}
