package eval

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestSemverPrecedenceOrder(t *testing.T) {
	ordered := []string{
		"1.0.0-alpha",
		"1.0.0-alpha.1",
		"1.0.0-alpha.beta",
		"1.0.0-beta",
		"1.0.0-beta.2",
		"1.0.0-beta.11",
		"1.0.0-rc.1",
		"1.0.0",
		"1.0.1",
		"1.1.0",
		"2.0.0",
		"10.0.0",
	}
	for i := range ordered {
		for j := range ordered {
			a, err := parseVersion(ordered[i])
			if err != nil {
				t.Fatalf("parse %s: %v", ordered[i], err)
			}
			b, err := parseVersion(ordered[j])
			if err != nil {
				t.Fatalf("parse %s: %v", ordered[j], err)
			}
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := compareVersions(a, b); got != want {
				t.Errorf("compare(%s, %s) = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}
}

func TestSemverEqualityAndShortForms(t *testing.T) {
	equal := [][2]string{
		{"1.0.0", "1"},
		{"1.0.0", "1.0"},
		{"v1.2.3", "1.2.3"},
		{"1.0.0", "1.0.0+build.5"},
		{"1.0.0-rc.1+sha.abc", "1.0.0-rc.1"},
		{"1.0.0+001", "v1.0.0+exp.sha.5114f85"},
		{"1.0.0-0", "1.0.0-0"},
		{"18446744073709551616.0.0", "18446744073709551616"},
	}
	for _, p := range equal {
		a, err := parseVersion(p[0])
		if err != nil {
			t.Fatalf("parse %s: %v", p[0], err)
		}
		b, err := parseVersion(p[1])
		if err != nil {
			t.Fatalf("parse %s: %v", p[1], err)
		}
		if got := compareVersions(a, b); got != 0 {
			t.Errorf("compare(%s, %s) = %d, want 0", p[0], p[1], got)
		}
	}
}

func TestSemverHugeNumbersDoNotOverflow(t *testing.T) {
	big := "99999999999999999999999999999999999999"
	bigger := "100000000000000000000000000000000000000"
	a, err := parseVersion(big + ".0.0")
	if err != nil {
		t.Fatal(err)
	}
	b, err := parseVersion(bigger + ".0.0")
	if err != nil {
		t.Fatal(err)
	}
	if compareVersions(a, b) != -1 || compareVersions(b, a) != 1 {
		t.Errorf("%s and %s compared wrongly", big, bigger)
	}
	c, _ := parseVersion("1.0.0-" + bigger)
	d, _ := parseVersion("1.0.0-" + big)
	if compareVersions(c, d) != 1 {
		t.Errorf("long numeric prerelease identifiers compared wrongly")
	}
}

func TestSemverInvalidVersions(t *testing.T) {
	invalid := []string{
		"",
		"v",
		"V1.0.0",
		"vv1.0.0",
		"1.2.3.4",
		"01.0.0",
		"1.02.0",
		"1.0.00",
		"-1.0.0",
		"1.-2.0",
		"1.+2.0",
		" 1.0.0",
		"1.0.0 ",
		"1 .0.0",
		"1..0",
		"a.b",
		"1.0.0-",
		"1.0.0-alpha..1",
		"1.0.0-01",
		"1.0.0-alpha_beta",
		"1.0.0-a$",
		"1.0.0+",
		"1.0.0+a..b",
		"1.0.0-alpha+",
		"1.0.0-alpha+bad_char",
		"1e3",
		"1.0.0\n",
	}
	for _, s := range invalid {
		if _, err := parseVersion(s); err == nil {
			t.Errorf("parseVersion(%q) accepted an invalid version", s)
		}
	}
}

func TestSemverOperatorsOnConditions(t *testing.T) {
	cases := []struct {
		op    string
		got   any
		value any
		want  bool
	}{
		{"semver_eq", "1.10.0", "1.10", true},
		{"semver_eq", "v1.10.0+meta", "1.10.0", true},
		{"semver_gt", "1.10.0", "1.9.0", true},
		{"semver_gt", "1.9.0", "1.10.0", false},
		{"semver_gt", "1.0.0", "1.0.0", false},
		{"semver_gte", "1.0.0", "1.0.0", true},
		{"semver_gte", "1.0.0-rc.1", "1.0.0", false},
		{"semver_lt", "1.0.0-beta.11", "1.0.0-beta.2", false},
		{"semver_lt", "1.0.0-beta.2", "1.0.0-beta.11", true},
		{"semver_lte", "1.0.0", "1.0.0-rc.1", false},
		{"semver_lte", "1.0.0-rc.1", "1.0.0", true},
		{"semver_gt", "1.0.0", "1.0.0-rc.1", true},
		{"semver_eq", 1.5, "1.5", false},
		{"semver_eq", "1.5", 1.5, false},
		{"semver_gt", "not a version", "1.0.0", false},
		{"semver_gt", nil, "1.0.0", false},
		{"semver_gt", []any{"2.0.0"}, "1.0.0", false},
		{"semver_gt", "2.0.0", "1.01.0", false},
		{"semver_gt", "2.0.0", "bad", false},
		{"semver_gt", "2.0.0", nil, false},
	}
	for _, c := range cases {
		cond := Condition{Attr: "app", Op: c.op, Value: c.value}
		if got := cond.match(map[string]any{"app": c.got}); got != c.want {
			t.Errorf("%s got=%v value=%v: match = %v, want %v", c.op, c.got, c.value, got, c.want)
		}
	}
}

func TestSemverOperandErrors(t *testing.T) {
	for _, op := range []string{"semver_eq", "semver_gt", "semver_lt", "semver_gte", "semver_lte"} {
		for _, value := range []any{"1.01.0", "", 1.5, nil, []any{"1.0.0"}, "x"} {
			if err := (Condition{Attr: "app", Op: op, Value: value}).Validate(); err == nil {
				t.Errorf("%s with operand %v: Validate accepted it", op, value)
			}
		}
		if err := (Condition{Attr: "app", Op: op, Value: "v1.2"}).Validate(); err != nil {
			t.Errorf("%s with v1.2: %v", op, err)
		}
	}
}

func TestRegexOperandLimits(t *testing.T) {
	cases := []struct {
		name    string
		pattern string
		valid   bool
	}{
		{"simple", `^v[0-9]+$`, true},
		{"exactly 256 bytes", strings.Repeat("a", 256), true},
		{"257 bytes", strings.Repeat("a", 257), false},
		{"invalid syntax", `(abc`, false},
		{"unknown escape", `\q`, false},
		{"repeat bomb rejected by RE2 limits", `a{1001}`, false},
	}
	for _, c := range cases {
		err := (Condition{Attr: "app", Op: "regex", Value: c.pattern}).Validate()
		if (err == nil) != c.valid {
			t.Errorf("%s: Validate error = %v, want valid %v", c.name, err, c.valid)
		}
	}
	if err := (Condition{Attr: "app", Op: "regex", Value: 5}).Validate(); err == nil {
		t.Error("non-string regex operand accepted")
	}
}

func TestRegexMatching(t *testing.T) {
	cases := []struct {
		pattern string
		got     any
		want    bool
	}{
		{`^checkout-[0-9]+$`, "checkout-42", true},
		{`^checkout-[0-9]+$`, "xcheckout-42", false},
		{`pro`, "enterprise-pro", true},
		{`^a$`, 5, false},
		{`^a$`, nil, false},
		{`^a$`, []any{"a"}, false},
		{`(`, "anything", false},
		{`x`, strings.Repeat("a", 4096) + "x", false},
		{`a`, strings.Repeat("a", 4096), true},
		{strings.Repeat("a", 257), strings.Repeat("a", 257), false},
	}
	for _, c := range cases {
		cond := Condition{Attr: "v", Op: "regex", Value: c.pattern}
		if got := cond.match(map[string]any{"v": c.got}); got != c.want {
			t.Errorf("regex %q on %.20v: got %v, want %v", c.pattern, c.got, got, c.want)
		}
	}
}

func TestRegexCacheIsBoundedAndStartsEmptyWhenFull(t *testing.T) {
	regexCache.Store(nil)
	defer regexCache.Store(nil)
	for i := 0; i < maxCachedRegexes; i++ {
		compiledRegex("p" + strconv.Itoa(i))
	}
	if n := len(*regexCache.Load()); n != maxCachedRegexes {
		t.Fatalf("cache holds %d patterns, want %d", n, maxCachedRegexes)
	}
	compiledRegex("overflow")
	if n := len(*regexCache.Load()); n != 1 {
		t.Fatalf("after overflow cache holds %d patterns, want 1", n)
	}
	if re := compiledRegex("p5"); re == nil || !re.MatchString("p5") {
		t.Fatal("pattern compiled again after rollover does not match")
	}
}

func TestRegexCacheRaceWithManyGoroutines(t *testing.T) {
	regexCache.Store(nil)
	defer regexCache.Store(nil)
	var wg sync.WaitGroup
	for g := 0; g < 64; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				pattern := "g" + strconv.Itoa((g*2000+i)%3000)
				cond := Condition{Attr: "v", Op: "regex", Value: pattern}
				if !cond.match(map[string]any{"v": pattern}) {
					t.Errorf("pattern %q did not match its own value", pattern)
					return
				}
				if cond.match(map[string]any{"v": "zzz"}) {
					t.Errorf("pattern %q matched zzz", pattern)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	if n := len(*regexCache.Load()); n > maxCachedRegexes {
		t.Fatalf("cache holds %d patterns, more than %d", n, maxCachedRegexes)
	}
}

func TestFlagRuleOperandValidation(t *testing.T) {
	bad := []Condition{
		{Attr: "app", Op: "semver_gt", Value: "1.01"},
		{Attr: "app", Op: "regex", Value: "("},
		{Attr: "app", Op: "regex", Value: strings.Repeat("a", 257)},
	}
	for _, c := range bad {
		if err := (Rule{Conditions: []Condition{c}, Value: json.RawMessage(`true`)}).Validate(); err == nil {
			t.Errorf("flag rule with %+v: Validate accepted it", c)
		}
	}
	good := []Rule{
		{Conditions: []Condition{{Attr: "app", Op: "semver_gte", Value: "2.0"}}, Value: json.RawMessage(`true`)},
		{Conditions: []Condition{{Attr: "app", Op: "regex", Value: "^a"}}, Value: json.RawMessage(`true`)},
		{Conditions: []Condition{{Attr: "app", Op: "contains", Value: "x"}, {Op: "something-old", Value: 1}}, Value: json.RawMessage(`true`)},
	}
	for _, r := range good {
		if err := r.Validate(); err != nil {
			t.Errorf("valid rule %+v: %v", r.Conditions, err)
		}
	}
}

func TestConditionValidateRejectsUnknownOperator(t *testing.T) {
	if err := (Condition{Attr: "a", Op: "startswith", Value: "x"}).Validate(); err == nil {
		t.Error("unknown operator accepted")
	}
	for _, op := range []string{"eq", "neq", "in", "contains", "gt", "lt"} {
		if err := (Condition{Attr: "a", Op: op, Value: 1}).Validate(); err != nil {
			t.Errorf("old operator %s: %v", op, err)
		}
	}
}

func BenchmarkEvaluate(b *testing.B) {
	f := Flag{
		Enabled: true,
		Default: json.RawMessage(`false`),
		Rules: []Rule{
			{Conditions: []Condition{{"country", "in", []any{"PL", "DE"}}, {"age", "gt", 17.0}}, Value: json.RawMessage(`true`)},
			{Conditions: []Condition{{"plan", "contains", "pro"}, {"tenant", "eq", "acme"}}, Value: json.RawMessage(`"x"`)},
		},
	}
	ctx := map[string]any{"country": "US", "age": 30.0, "plan": "enterprise-pro", "tenant": "beta"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.Evaluate(ctx)
	}
}

func BenchmarkEvaluateNewOperators(b *testing.B) {
	f := Flag{
		Enabled: true,
		Default: json.RawMessage(`false`),
		Rules: []Rule{
			{Conditions: []Condition{{"app", "semver_gte", "2.1.0"}, {"email", "regex", `@example\.com$`}}, Value: json.RawMessage(`true`)},
		},
	}
	ctx := map[string]any{"app": "2.4.0-rc.1", "email": "ana@example.com"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.Evaluate(ctx)
	}
}
