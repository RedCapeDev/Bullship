package eval

import (
	"encoding/json"
	"hash/fnv"
	"math"
	"strconv"
	"testing"
)

func TestFmix32KnownValues(t *testing.T) {
	for in, want := range map[uint32]uint32{0: 0, 1: 0x514e28b7, 0xffffffff: 0x81f16f39} {
		if got := fmix32(in); got != want {
			t.Errorf("fmix32(%#x) = %#x, want %#x", in, got, want)
		}
	}
}

func TestBucketIsMixedFNV1a(t *testing.T) {
	for _, c := range []struct {
		seed, value string
		n           uint32
	}{
		{"new-checkout", "user-1", 10000},
		{"new-checkout:variant", "42", 1000},
		{"", "", 7},
		{"é", "日本", 10000},
	} {
		h := fnv.New32a()
		_, _ = h.Write([]byte(c.seed + ":" + c.value))
		if got, want := bucket(c.seed, c.value, c.n), fmix32(h.Sum32())%c.n; got != want {
			t.Errorf("bucket(%q,%q,%d) = %d, want %d", c.seed, c.value, c.n, got, want)
		}
	}
}

func TestBucketsOfDifferentFlagsAreIndependent(t *testing.T) {
	flags := []string{"new-checkout", "new-search", "exp-a", "exp-c", "banner1", "banner3", "search-v2", "pricing"}
	const users = 20000
	limit := 5 / math.Sqrt(users)
	for _, space := range []struct {
		suffix string
		n      uint32
	}{{"", 10000}, {":variant", 1000}} {
		sides := make([][]bool, len(flags))
		for f, key := range flags {
			for i := 0; i < users; i++ {
				sides[f] = append(sides[f], bucket(key+space.suffix, "user-"+strconv.Itoa(i), space.n) < space.n/2)
			}
		}
		for a := range flags {
			for b := a + 1; b < len(flags); b++ {
				same := 0
				for i := 0; i < users; i++ {
					if sides[a][i] == sides[b][i] {
						same++
					}
				}
				if r := 2*float64(same)/users - 1; math.Abs(r) > limit {
					t.Errorf("%s and %s in %d buckets: correlation %.3f, want within %.3f", flags[a], flags[b], space.n, r, limit)
				}
			}
		}
	}
}

func TestRolloutThresholdAndStickyValue(t *testing.T) {
	for p, want := range map[float64]uint32{0: 0, 100: 10000, 25: 2500, 0.29: 29, 33.33: 3333, 0.01: 1, 99.99: 9999} {
		if got := rolloutThreshold(p); got != want {
			t.Errorf("rolloutThreshold(%v) = %d, want %d", p, got, want)
		}
	}
	for _, c := range []struct {
		in   any
		want string
		ok   bool
	}{
		{"u1", "u1", true}, {float64(42), "42", true}, {1.5, "1.5", true},
		{true, "true", true}, {false, "false", true}, {"", "", false},
		{nil, "", false}, {map[string]any{}, "", false}, {[]any{"a"}, "", false},
	} {
		got, ok := stickyValue(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("stickyValue(%#v) = %q,%v", c.in, got, ok)
		}
	}
}

func TestRuleValidate(t *testing.T) {
	v := func(a, b int) []Variant {
		return []Variant{{json.RawMessage(`"a"`), a}, {json.RawMessage(`"b"`), b}}
	}
	cases := []struct {
		name string
		rule Rule
		ok   bool
	}{
		{"empty", Rule{}, true},
		{"percent zero", Rule{Rollout: &Rollout{Percent: 0}}, true},
		{"percent hundred", Rule{Rollout: &Rollout{Percent: 100}}, true},
		{"percent decimals", Rule{Rollout: &Rollout{Percent: 33.33}}, true},
		{"percent negative", Rule{Rollout: &Rollout{Percent: -0.01}}, false},
		{"percent too high", Rule{Rollout: &Rollout{Percent: 100.01}}, false},
		{"percent extra decimals", Rule{Rollout: &Rollout{Percent: 12.345}}, false},
		{"percent nan", Rule{Rollout: &Rollout{Percent: math.NaN()}}, false},
		{"weights", Rule{Variants: v(500, 500)}, true},
		{"weights zero", Rule{Variants: v(1000, 0)}, true},
		{"weights 999", Rule{Variants: v(500, 499)}, false},
		{"negative weight", Rule{Variants: v(1100, -100)}, false},
		{"variant missing value", Rule{Variants: []Variant{{nil, 1000}}}, false},
		{"variants and value", Rule{Value: json.RawMessage(`true`), Variants: v(500, 500)}, false},
		{"variants and null", Rule{Value: json.RawMessage(`null`), Variants: v(500, 500)}, true},
	}
	for _, c := range cases {
		err := c.rule.Validate()
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func rolloutCfg(key string, rule Rule) *Config {
	return &Config{Flags: map[string]Flag{
		key: {Key: key, Enabled: true, Default: json.RawMessage(`false`), Rules: []Rule{rule}},
	}, Segments: map[string]Segment{}}
}

func TestRolloutAndVariants(t *testing.T) {
	rollout := rolloutCfg("f", Rule{
		Value:   json.RawMessage(`true`),
		Rollout: &Rollout{Percent: 25},
	})
	hits := 0
	for i := 0; i < 100000; i++ {
		ctx := map[string]any{"userId": "user-" + strconv.Itoa(i)}
		if v, reason, _ := rollout.Evaluate("f", ctx); string(v) == "true" && reason == "rule:0" {
			hits++
		}
	}
	if hits < 24500 || hits > 25500 {
		t.Fatalf("25%% rollout hits = %d", hits)
	}

	variants := rolloutCfg("f", Rule{
		Variants: []Variant{{Value: json.RawMessage(`"a"`), Weight: 500}, {Value: json.RawMessage(`"b"`), Weight: 500}},
	})
	for i := 0; i < 1000; i++ {
		ctx := map[string]any{"userId": "user-" + strconv.Itoa(i)}
		_, reason, _ := variants.Evaluate("f", ctx)
		if reason == "disabled" || (reason != "rule:0:variant:0" && reason != "rule:0:variant:1") {
			t.Fatalf("variant reason = %q", reason)
		}
	}

	missing := rolloutCfg("f", Rule{Value: json.RawMessage(`true`), Rollout: &Rollout{Percent: 100}})
	if v, reason, _ := missing.Evaluate("f", map[string]any{}); string(v) != "false" || reason != "default" {
		t.Fatalf("missing stickiness = %s/%s", v, reason)
	}
}
