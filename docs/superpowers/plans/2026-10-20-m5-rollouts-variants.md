# M5 Percentage Rollouts and A/B Variants Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A rule can release to a growing percentage of users (`rollout`) and split matching traffic between several values (`variants`), identically on the server, in the Go SDK and in the UI Playground.

**Architecture:** All logic lives in the shared `eval` package (`eval/rollout.go`), so the server, `eval.Config` consumers and the Go SDK cannot disagree. A rule that already matched on conditions and segments goes through one private step, `Rule.pick`, which applies the rollout gate and then the variant choice. Writes are validated in `Store.PutState` through `Rule.Validate`; `ErrInvalid` becomes 400. The UI gets a rollout slider and a variants table in `RuleEditor.svelte` and a variant badge in the Playground.

**Tech Stack:** Go stdlib only (FNV-1a is hand-rolled, no allocation), plain `testing` + `httptest`, Svelte 5 + TypeScript.

**Spec:** [docs/superpowers/specs/2026-10-20-core-milestones-m2-m5-design.md](../specs/2026-10-20-core-milestones-m2-m5-design.md) §M5. Contract: [milestones index](2026-10-20-milestones-index.md) "M5: produces".

**Precondition:** Every milestone before M5 in the index has merged. In particular: `eval.Config.Evaluate(key, ctx) (json.RawMessage, string, bool)` exists (M2), `eval.Rule` has `Segments` and the rule loop checks conditions and segments (M3), `Store.PutState` writes through `recordEvent` (M4), `RuleEditor.svelte` and `Playground.svelte` are live (M3), and the Go SDK `sdk/go` evaluates through `eval.Config` (M2).

## Global Constraints

- No new Go or npm dependencies.
- `rollout.percent` is 0–100 with at most 2 decimals. `rollout.stickiness` is a context attribute, default `userId`.
- A rule with a rollout matches only if its conditions and segments match **and** `bucket(flagKey, stickinessValue, 10000) < round(percent × 100)`. Buckets are 0–9999.
- A missing stickiness attribute means no match (deterministic, never random).
- Variant weights are integers summing to **1000**. The chosen variant is `bucket(flagKey + ":variant", stickinessValue, 1000)` mapped through cumulative weights. Reason: `rule:<n>:variant:<i>`; the variant's value replaces the rule's `value`.
- Bucketing: 32-bit FNV-1a (offset basis 2166136261, prime 16777619) of the bytes of `seed + ":" + value`, modulo the bucket count. Number context values are formatted with `strconv.FormatFloat(v, 'f', -1, 64)`, booleans as `true`/`false`.
- Validation on write returns 400 when: `percent` is out of range or has more than 2 decimals; weights do not sum to 1000; `variants` is non-empty while `value` is set.
- Errors are plain-text `http.Error` bodies; status comes from `ErrInvalid` only.
- Known ceilings get a `ponytail:` comment.

## Review Focus

1. **Rounding at the gate.** `percent: 0.29` is `28.999999999999996` after `× 100`; it must mean threshold 29, and `0` / `100` must mean nobody / everybody. Test in Task 1 (`TestRolloutThreshold`) and Task 2 (`TestRolloutZeroAndHundred`).
2. **Unusable stickiness values.** Missing, empty string, `null`, object, array: the rule does not match and evaluation continues with the next rule. Test in Task 2 (`TestRolloutMissingStickiness`).
3. **Raising the percentage must only add users.** Nobody who was in at 10% may drop out at 30%. `TestRolloutMonotonic` in Task 2.
4. **Different flags must not share the same lucky users.** `TestRolloutFlagsDecorrelated` in Task 2.
5. **Numeric user ids.** `userId: 42` (JSON number) and `"42"` land in the same bucket, and the same JSON number gives the same result in server and SDK. `TestStickinessFormats` in Task 2 and the mixed-type contexts in Task 4.
6. **Rejected write leaves old state.** A 400 must not change what evaluates. `TestInvalidRolloutRejected` in Task 3.

---

### Task 1: `bucket`, types and validation

**Files:**
- Create: `eval/rollout.go`
- Modify: `eval/eval.go` (the `Rule` struct only)
- Test: `eval/rollout_test.go`

**Interfaces:**
- Consumes: `eval.Rule` from M2/M3 (`Conditions`, `Segments`, `Value json.RawMessage`).
- Produces (exact, from the index):
  - `type Rollout struct { Percent float64 \`json:"percent"\`; Stickiness string \`json:"stickiness,omitempty"\` }`
  - `type Variant struct { Value json.RawMessage \`json:"value"\`; Weight int \`json:"weight"\` }`
  - `Rule` gains `Rollout *Rollout \`json:"rollout,omitempty"\`` and `Variants []Variant \`json:"variants,omitempty"\``
  - `func bucket(seed, value string, n uint32) uint32`
  - `func (r Rule) Validate() error` (plain errors, not wrapped; `Store` wraps with `ErrInvalid`)
- Private helpers used by Task 2: `func rolloutThreshold(percent float64) uint32`, `func stickyValue(v any) (string, bool)`, `const defaultStickiness = "userId"`.

- [ ] **Step 1: Write the failing tests** in `eval/rollout_test.go` (`package eval`)

```go
func TestBucketMatchesFNV1a(t *testing.T) { // stdlib hash/fnv is the oracle
	for _, c := range []struct{ seed, value string; n uint32 }{
		{"new-checkout", "user-1", 10000}, {"new-checkout:variant", "42", 1000}, {"", "", 7}, {"é", "日本", 10000},
	} {
		h := fnv.New32a()
		h.Write([]byte(c.seed + ":" + c.value))
		if got, want := bucket(c.seed, c.value, c.n), h.Sum32()%c.n; got != want {
			t.Errorf("bucket(%q,%q,%d) = %d, want %d", c.seed, c.value, c.n, got, want)
		}
	}
}

func TestBucketStable(t *testing.T) {
	if bucket("f", "u1", 10000) != bucket("f", "u1", 10000) { t.Fatal("not deterministic") }
	if bucket("f", "u1", 1) != 0 { t.Fatal("n=1 must give 0") }
}

func TestBucketDistribution(t *testing.T) {
	in25, inHalf := 0, 0
	for i := 0; i < 100000; i++ {
		u := "user-" + strconv.Itoa(i)
		if bucket("flag", u, 10000) < 2500 { in25++ }
		if bucket("flag:variant", u, 1000) < 500 { inHalf++ }
	}
	if in25 < 24500 || in25 > 25500 { t.Errorf("25%% rollout hit %d of 100000, want 25000±500", in25) }
	if inHalf < 49500 || inHalf > 50500 { t.Errorf("500/1000 hit %d of 100000, want 50000±500", inHalf) }
}

func TestRolloutThreshold(t *testing.T) {
	for p, want := range map[float64]uint32{0: 0, 100: 10000, 25: 2500, 0.29: 29, 33.33: 3333, 0.01: 1, 99.99: 9999} {
		if got := rolloutThreshold(p); got != want { t.Errorf("rolloutThreshold(%v) = %d, want %d", p, got, want) }
	}
}

func TestStickyValue(t *testing.T) {
	for _, c := range []struct{ in any; want string; ok bool }{
		{"u1", "u1", true}, {float64(42), "42", true}, {1.5, "1.5", true}, {1e21, "1000000000000000000000", true},
		{true, "true", true}, {false, "false", true},
		{"", "", false}, {nil, "", false}, {map[string]any{}, "", false}, {[]any{"a"}, "", false},
	} {
		if got, ok := stickyValue(c.in); got != c.want || ok != c.ok { t.Errorf("stickyValue(%#v) = %q,%v", c.in, got, ok) }
	}
}

func TestRuleValidate(t *testing.T) {
	v := func(a, b int) []Variant { return []Variant{{json.RawMessage(`"a"`), a}, {json.RawMessage(`"b"`), b}} }
	for _, c := range []struct{ name string; r Rule; ok bool }{
		{"empty rule", Rule{}, true},
		{"percent 0", Rule{Rollout: &Rollout{Percent: 0}}, true},
		{"percent 100", Rule{Rollout: &Rollout{Percent: 100}}, true},
		{"percent 33.33", Rule{Rollout: &Rollout{Percent: 33.33}}, true},
		{"percent -0.01", Rule{Rollout: &Rollout{Percent: -0.01}}, false},
		{"percent 100.01", Rule{Rollout: &Rollout{Percent: 100.01}}, false},
		{"percent 12.345", Rule{Rollout: &Rollout{Percent: 12.345}}, false},
		{"percent NaN", Rule{Rollout: &Rollout{Percent: math.NaN()}}, false},
		{"weights 500+500", Rule{Variants: v(500, 500)}, true},
		{"weights with zero", Rule{Variants: v(1000, 0)}, true},
		{"weights 999", Rule{Variants: v(500, 499)}, false},
		{"weights 1001", Rule{Variants: v(501, 500)}, false},
		{"negative weight", Rule{Variants: v(1100, -100)}, false},
		{"variant without value", Rule{Variants: []Variant{{nil, 1000}}}, false},
		{"variants + value", Rule{Value: json.RawMessage(`true`), Variants: v(500, 500)}, false},
		{"variants + null value", Rule{Value: json.RawMessage(`null`), Variants: v(500, 500)}, true},
		{"rollout + variants", Rule{Rollout: &Rollout{Percent: 50}, Variants: v(500, 500)}, true},
	} {
		if err := c.r.Validate(); (err == nil) != c.ok { t.Errorf("%s: err = %v, want ok=%v", c.name, err, c.ok) }
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./eval -run 'Bucket|Rollout|Sticky|RuleValidate' -v`
Expected: FAIL (build error: `bucket`, `rolloutThreshold`, `stickyValue`, `Rollout`, `Variant` undefined).

- [ ] **Step 3: Implement** in `eval/rollout.go` and `eval/eval.go`

Signatures as in Interfaces. Add the two fields to `Rule` in `eval/eval.go`. Algorithm for `bucket` (allocation-free: no string concatenation, no `hash/fnv`):

```go
h := uint32(2166136261)
for i := 0; i < len(seed); i++ { h = (h ^ uint32(seed[i])) * 16777619 }
h = (h ^ ':') * 16777619
for i := 0; i < len(value); i++ { h = (h ^ uint32(value[i])) * 16777619 }
return h % n
```

- `rolloutThreshold(p)` = `uint32(math.Round(p * 100))`.
- `stickyValue`: `string` non-empty → itself; `float64` → `strconv.FormatFloat(v, 'f', -1, 64)`; `bool` → `"true"`/`"false"`; everything else (including `""`, `nil`) → `"", false`.
- `Validate` order: rollout (reject NaN; reject `p < 0 || p > 100`; reject `math.Abs(p*100-math.Round(p*100)) > 1e-6`), then variants (each `Weight >= 0`, each `Value` non-empty; sum == 1000; `Rule.Value` must be empty or the literal `null`). Error text names the field, e.g. `rollout.percent must be 0-100 with at most 2 decimals`, `variant weights must sum to 1000, got 999`, `value must be empty when variants are set`.

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./eval`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add eval/rollout.go eval/eval.go eval/rollout_test.go
git commit -m "feat(eval): bucket, Rollout/Variant types and Rule.Validate"
```

---

### Task 2: Evaluation with rollout and variants

**Files:**
- Modify: `eval/rollout.go`; `eval/eval.go` (the rule loop in `Config.Evaluate`, at the spot where a rule has just matched on conditions and segments)
- Test: `eval/rollout_test.go`

**Interfaces:**
- Consumes: Task 1 names; `Config{Flags map[string]Flag}.Evaluate(key string, ctx map[string]any) (json.RawMessage, string, bool)`.
- Produces: `func (r Rule) pick(flagKey string, ctx map[string]any) (value json.RawMessage, reasonSuffix string, ok bool)` (private). `ok=false` means the rule does not match. Reason becomes `"rule:" + n + reasonSuffix`, where the suffix is `""` or `":variant:<i>"`.

- [ ] **Step 1: Write the failing tests** in `eval/rollout_test.go`

Helpers: `func cfg(key string, rules ...Rule) *Config` builds an enabled flag with `Default: false` and the rules; `func users(n int) []map[string]any` gives `{"userId": "user-<i>"}`; `func evalAll(c *Config, key string, ctxs []map[string]any) (hits int)` counts results with reason starting `rule:`.

```go
func TestRolloutDistribution(t *testing.T) {
	c := cfg("f", Rule{Value: json.RawMessage(`true`), Rollout: &Rollout{Percent: 25}})
	if hits := evalAll(c, "f", users(100000)); hits < 24500 || hits > 25500 { t.Fatalf("hits = %d, want 25000±500", hits) }
	for _, u := range users(100) { // non-matching users get the default, with reason "default"
		if v, reason, _ := c.Evaluate("f", u); reason == "default" && string(v) != "false" { t.Fatalf("default path returned %s", v) }
	}
}

func TestRolloutZeroAndHundred(t *testing.T) {
	zero := cfg("f", Rule{Value: json.RawMessage(`true`), Rollout: &Rollout{Percent: 0}})
	full := cfg("f", Rule{Value: json.RawMessage(`true`), Rollout: &Rollout{Percent: 100}})
	if n := evalAll(zero, "f", users(5000)); n != 0 { t.Errorf("0%% matched %d", n) }
	if n := evalAll(full, "f", users(5000)); n != 5000 { t.Errorf("100%% matched %d", n) }
}

func TestRolloutMonotonic(t *testing.T) {
	lo := cfg("f", Rule{Value: json.RawMessage(`true`), Rollout: &Rollout{Percent: 10}})
	hi := cfg("f", Rule{Value: json.RawMessage(`true`), Rollout: &Rollout{Percent: 30}})
	for _, u := range users(10000) {
		_, r1, _ := lo.Evaluate("f", u)
		_, r2, _ := hi.Evaluate("f", u)
		if r1 == "rule:0" && r2 != "rule:0" { t.Fatalf("%v in at 10%% but out at 30%%", u) }
	}
}

func TestRolloutFlagsDecorrelated(t *testing.T) {
	a := cfg("a", Rule{Value: json.RawMessage(`true`), Rollout: &Rollout{Percent: 50}})
	b := cfg("b", Rule{Value: json.RawMessage(`true`), Rollout: &Rollout{Percent: 50}})
	same := 0
	for _, u := range users(10000) {
		_, r1, _ := a.Evaluate("a", u)
		_, r2, _ := b.Evaluate("b", u)
		if r1 == r2 { same++ }
	}
	if same < 4500 || same > 5500 { t.Fatalf("agreement = %d of 10000, want ~5000 (independent)", same) }
}

func TestRolloutMissingStickiness(t *testing.T) {
	c := cfg("f",
		Rule{Value: json.RawMessage(`"rolled"`), Rollout: &Rollout{Percent: 100}},
		Rule{Value: json.RawMessage(`"fallback"`)})
	for _, ctx := range []map[string]any{{}, {"userId": ""}, {"userId": nil}, {"userId": map[string]any{}}, {"userId": []any{"x"}}, {"other": "x"}} {
		v, reason, _ := c.Evaluate("f", ctx)
		if string(v) != `"fallback"` || reason != "rule:1" { t.Errorf("ctx %v: %s %s, want fallback rule:1", ctx, v, reason) }
	}
}

func TestRolloutCustomStickiness(t *testing.T) {
	c := cfg("f", Rule{Value: json.RawMessage(`true`), Rollout: &Rollout{Percent: 50, Stickiness: "orgId"}})
	got := map[string]bool{}
	for i := 0; i < 200; i++ { // same org, different users: same result
		_, r, _ := c.Evaluate("f", map[string]any{"userId": "u" + strconv.Itoa(i), "orgId": "org-7"})
		got[r] = true
	}
	if len(got) != 1 { t.Fatalf("results vary within one org: %v", got) }
	if _, r, _ := c.Evaluate("f", map[string]any{"userId": "u1"}); r != "default" { t.Fatalf("missing orgId: %s", r) }
}

func TestStickinessFormats(t *testing.T) {
	c := cfg("f", Rule{Variants: []Variant{{json.RawMessage(`"a"`), 500}, {json.RawMessage(`"b"`), 500}}})
	for i := 0; i < 500; i++ {
		n, s := strconv.Itoa(i), strconv.Itoa(i)
		v1, r1, _ := c.Evaluate("f", map[string]any{"userId": float64(i)})
		v2, r2, _ := c.Evaluate("f", map[string]any{"userId": s})
		if string(v1) != string(v2) || r1 != r2 { t.Fatalf("%s: number and string differ: %s %s vs %s %s", n, v1, r1, v2, r2) }
	}
}

func TestVariantsSplit(t *testing.T) {
	c := cfg("f", Rule{Variants: []Variant{{json.RawMessage(`"a"`), 500}, {json.RawMessage(`"b"`), 300}, {json.RawMessage(`"c"`), 200}, {json.RawMessage(`"never"`), 0}}})
	count := map[string]int{}
	for _, u := range users(100000) {
		v, reason, ok := c.Evaluate("f", u)
		if !ok { t.Fatal("flag missing") }
		count[reason]++
		want := map[string]string{"rule:0:variant:0": `"a"`, "rule:0:variant:1": `"b"`, "rule:0:variant:2": `"c"`}[reason]
		if string(v) != want { t.Fatalf("reason %s carries value %s, want %s", reason, v, want) }
	}
	for reason, want := range map[string]int{"rule:0:variant:0": 50000, "rule:0:variant:1": 30000, "rule:0:variant:2": 20000} {
		if d := count[reason] - want; d < -500 || d > 500 { t.Errorf("%s = %d, want %d±500", reason, count[reason], want) }
	}
	if count["rule:0:variant:3"] != 0 { t.Error("zero-weight variant was chosen") }
}

func TestVariantsWithRollout(t *testing.T) {
	c := cfg("f", Rule{Rollout: &Rollout{Percent: 50}, Variants: []Variant{{json.RawMessage(`"a"`), 500}, {json.RawMessage(`"b"`), 500}}})
	in, v0 := 0, 0
	for _, u := range users(100000) {
		_, reason, _ := c.Evaluate("f", u)
		switch reason {
		case "default":
		case "rule:0:variant:0": in++; v0++
		case "rule:0:variant:1": in++
		default: t.Fatalf("unexpected reason %s", reason)
		}
	}
	if in < 49500 || in > 50500 { t.Errorf("rolled-out = %d, want 50000±500", in) }
	if share := float64(v0) / float64(in); share < 0.49 || share > 0.51 { t.Errorf("variant 0 share inside rollout = %.3f, want 0.5±0.01", share) }
}

func TestVariantsNeedStickiness(t *testing.T) {
	c := cfg("f", Rule{Variants: []Variant{{json.RawMessage(`"a"`), 1000}}})
	if _, reason, _ := c.Evaluate("f", map[string]any{}); reason != "default" { t.Fatalf("reason = %s, want default", reason) }
}

func TestRuleOrderAndConditionsStillApply(t *testing.T) {
	c := cfg("f",
		Rule{Conditions: []Condition{{Attr: "country", Op: "eq", Value: "PL"}}, Value: json.RawMessage(`"pl"`), Rollout: &Rollout{Percent: 100}},
		Rule{Value: json.RawMessage(`"rest"`)})
	if v, r, _ := c.Evaluate("f", map[string]any{"userId": "u", "country": "DE"}); string(v) != `"rest"` || r != "rule:1" { t.Fatalf("%s %s", v, r) }
	if v, r, _ := c.Evaluate("f", map[string]any{"userId": "u", "country": "PL"}); string(v) != `"pl"` || r != "rule:0" { t.Fatalf("%s %s", v, r) }
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test ./eval -run 'Rollout|Variants|Stickiness|RuleOrder' -v`
Expected: FAIL (rollout rules currently match unconditionally, so distribution, zero-percent and missing-stickiness tests fail; `cfg`/`users`/`evalAll` helpers must be added in the same step so the failure is behavioural, not a build error).

- [ ] **Step 3: Implement `func (r Rule) pick(flagKey string, ctx map[string]any) (json.RawMessage, string, bool)`** in `eval/rollout.go`, and call it from the rule loop in `eval/eval.go`

The loop keeps its conditions/segments check; after it passes, call `pick`; `!ok` → `continue` to the next rule; else return `value, "rule:"+strconv.Itoa(i)+suffix, true`. Algorithm (not determined by tests):

```go
if r.Rollout == nil && len(r.Variants) == 0 { return r.Value, "", true }
attr := defaultStickiness
if r.Rollout != nil && r.Rollout.Stickiness != "" { attr = r.Rollout.Stickiness }
sv, ok := stickyValue(ctx[attr])
if !ok { return nil, "", false }
if r.Rollout != nil && bucket(flagKey, sv, 10000) >= rolloutThreshold(r.Rollout.Percent) { return nil, "", false }
if len(r.Variants) == 0 { return r.Value, "", true }
b, cum := int(bucket(flagKey+":variant", sv, 1000)), 0
for i, v := range r.Variants { cum += v.Weight; if b < cum { return v.Value, ":variant:" + strconv.Itoa(i), true } }
return nil, "", false // unreachable once Validate passed; ponytail: a hand-edited DB row with weights != 1000 falls through
```

Variants without a `rollout` use stickiness `userId`. The `flagKey+":variant"` seed keeps the variant choice independent of the rollout bucket.

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS (M1–M4 tests unchanged: rules without `rollout`/`variants` take the first line of `pick`).

- [ ] **Step 5: Commit**

```bash
git add eval/
git commit -m "feat(eval): percentage rollouts and weighted variants in rule evaluation"
```

---

### Task 3: Validation on write (400) and persistence

**Files:**
- Modify: `store.go` (`PutState`; add private `validateRules`)
- Test: `rollout_api_test.go`

**Interfaces:**
- Consumes: `eval.Rule.Validate` (Task 1); `ErrInvalid`; `newTestApp`, `do`, `put`.
- Produces: `func validateRules(rules []eval.Rule) error` in `store.go`; returns `fmt.Errorf("%w: rules[%d]: %v", ErrInvalid, i, err)`. `PutState` calls it before touching SQLite or memory, so every write path that ends in `PutState` (HTTP, B7 change-request apply, B9 actions, B10 releases) is covered.

- [ ] **Step 1: Write the failing tests** in `rollout_api_test.go` (`package main`)

```go
func setupFlag(t *testing.T) *httptest.Server {
	_, srv := newTestApp(t)
	put(t, srv, "/api/flags/f", `{"description":"x"}`)
	return srv
}

func TestInvalidRolloutRejected(t *testing.T) {
	srv := setupFlag(t)
	put(t, srv, "/api/environments/production/flags/f", `{"enabled":true,"default":false,"rules":[{"value":true}]}`)
	bad := map[string]string{
		"percent above 100":       `{"rollout":{"percent":100.5},"value":true}`,
		"percent below 0":         `{"rollout":{"percent":-1},"value":true}`,
		"three decimals":          `{"rollout":{"percent":12.345},"value":true}`,
		"weights 999":             `{"variants":[{"value":"a","weight":500},{"value":"b","weight":499}]}`,
		"weights 1001":            `{"variants":[{"value":"a","weight":501},{"value":"b","weight":500}]}`,
		"fractional weight":       `{"variants":[{"value":"a","weight":500.5},{"value":"b","weight":499.5}]}`,
		"variants and value":      `{"value":true,"variants":[{"value":"a","weight":1000}]}`,
		"variant missing value":   `{"variants":[{"weight":1000}]}`,
	}
	for name, rule := range bad {
		code, body := do(t, srv, "PUT", "/api/environments/production/flags/f", `{"enabled":true,"default":false,"rules":[`+rule+`]}`)
		if code != 400 { t.Errorf("%s: status %d (%s), want 400", name, code, body) }
	}
	code, body := do(t, srv, "POST", "/api/environments/production/evaluate/f", `{"userId":"u1"}`)
	if code != 200 || !strings.Contains(body, `"reason":"rule:0"`) { t.Fatalf("old state changed after rejected writes: %d %s", code, body) }
}

func TestValidRolloutAndVariantsRoundTrip(t *testing.T) {
	srv := setupFlag(t)
	put(t, srv, "/api/environments/production/flags/f",
		`{"enabled":true,"default":false,"rules":[
		  {"rollout":{"percent":33.33,"stickiness":"orgId"},"value":true},
		  {"value":null,"variants":[{"value":"a","weight":600},{"value":{"x":1},"weight":400}]}]}`)
	_, body := do(t, srv, "GET", "/api/flags", "")
	for _, want := range []string{`"percent":33.33`, `"stickiness":"orgId"`, `"weight":600`, `"weight":400`} {
		if !strings.Contains(body, want) { t.Errorf("GET /api/flags lacks %s: %s", want, body) }
	}
}

func TestEvaluateReportsVariantReason(t *testing.T) {
	srv := setupFlag(t)
	put(t, srv, "/api/environments/production/flags/f",
		`{"enabled":true,"default":"off","rules":[{"variants":[{"value":"a","weight":1000}]}]}`)
	_, body := do(t, srv, "POST", "/api/environments/production/evaluate/f", `{"userId":"anyone"}`)
	if !strings.Contains(body, `"value":"a"`) || !strings.Contains(body, `"reason":"rule:0:variant:0"`) { t.Fatalf("body = %s", body) }
}
```

- [ ] **Step 2: Run to verify failure**

Run: `go test -race -run 'Rollout|Variant' -v .`
Expected: FAIL (writes return 200 instead of 400).

- [ ] **Step 3: Implement `validateRules(rules []eval.Rule) error` in `store.go`** and call it at the top of `PutState`

If M3 already validates segment references in `PutState`, put this call next to it so one error path returns first. The fractional-weight case relies on `decode` mapping JSON type errors to `ErrInvalid` (M1 `errors.go`); if it does not, fix `decode` to wrap with `ErrInvalid`.

- [ ] **Step 4: Run to verify pass**

Run: `go vet ./... && go test -race ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add store.go rollout_api_test.go
git commit -m "feat: validate rollout and variants on state writes"
```

---

### Task 4: Server and Go SDK parity

**Files:**
- Test: `rollout_parity_test.go` (root, `package main`; imports `github.com/bullship/bullship/sdk/go`)
- Modify: none expected. A failure here means a real divergence; fix it in `eval/`, not in the test.

**Interfaces:**
- Consumes: `newTestApp` (returns `*App`, `*httptest.Server`), `(*Auth).CreateKey(ctx, name, KeyServer, env, nil)` returning `(APIKey, token, error)`, `bullship.New(ctx, bullship.Options{URL, Key, Env})`, `(*Client).Ready()`, `(*Client).Value(key, ctx) (json.RawMessage, string, bool)`.
- Produces: nothing.

- [ ] **Step 1: Write the test** `TestSDKMatchesServerForRolloutAndVariants`

Setup: flag `f`; state on `production`: `enabled:true`, `default:"off"`, rules: rule 0 `{"conditions":[{"attr":"country","op":"eq","value":"PL"}],"rollout":{"percent":40},"value":"pl"}`, rule 1 `{"rollout":{"percent":60,"stickiness":"orgId"},"variants":[{"value":"a","weight":700},{"value":"b","weight":300}]}`. Create a server key, `client, _ := bullship.New(...)`, wait on `<-client.Ready()` (2 s timeout).

Build 1000 contexts, `i` in 0..999: `userId` is `"user-<i>"` when `i%3==0`, `float64(i)` when `i%3==1` (sent as a JSON number), and absent when `i%3==2`; `orgId` is `"org-<i%50>"` for even `i`, else `float64(i%50)`; `country` is `"PL"` when `i%2==0`, else `"DE"`.

For each context: `POST /api/environments/production/evaluate/f` with the context as JSON body, decode `{key, value, reason}`; call `client.Value("f", ctx)`; require identical `reason` and byte-identical compacted `value` (use `json.Compact` on both). Also assert that over the 1000 contexts at least 3 distinct reasons occurred including one `rule:1:variant:0` and one `rule:1:variant:1` (guards against a vacuous test).

- [ ] **Step 2: Run**

Run: `go test -race -run TestSDKMatchesServer -v .`
Expected: PASS. If it fails, the diff of reason/value names the divergent context; fix in `eval/`.

- [ ] **Step 3: Commit**

```bash
git add rollout_parity_test.go
git commit -m "test: server and Go SDK agree on rollout and variant evaluation"
```

---

### Task 5: UI: rollout slider, variants table, Playground variant

**Files:**
- Modify: `web/src/api.ts` (types), `web/src/components/RuleEditor.svelte`, `web/src/pages/Playground.svelte`
- Create: `web/src/reason.ts`

**Interfaces:**
- Consumes: `Rule` type in `api.ts` (M3); the RuleEditor's existing rule-binding props; Playground's evaluate result `{key, value, reason}`.
- Produces:
  - `api.ts`: `type Rollout = { percent: number; stickiness?: string }`, `type Variant = { value: unknown; weight: number }`; `Rule` gains `rollout?: Rollout; variants?: Variant[]`.
  - `reason.ts`: `export function parseReason(r: string): { kind: 'rule' | 'default' | 'disabled' | 'other'; rule?: number; variant?: number }` (`rule:2:variant:1` → `{kind:'rule', rule:2, variant:1}`).

- [ ] **Step 1: Types and `parseReason`** as in Interfaces.

- [ ] **Step 2: RuleEditor.svelte.** Per rule, below conditions/segments, add:
  - **Rollout**: a checkbox "Gradual rollout". When on: `<input type="range" min=0 max=100 step=1>` bound with a number input (`step=0.01`, `min=0`, `max=100`) to `rule.rollout.percent`; a text input "Stickiness attribute" with placeholder `userId` that writes `stickiness` only when non-empty. Unchecking removes `rule.rollout`.
  - **Variants**: a checkbox "Split into variants". When on, the single "Value" input is hidden and `rule.value` is cleared; a table with columns Value (JSON text input, parsed on blur; invalid JSON shows red border and blocks save), Weight (integer 0–1000), and a remove button; an "Add variant" button (new row weight 0); a footer `Total <sum> / 1000` coloured red when ≠ 1000. Save is disabled while the sum ≠ 1000 or a value is invalid JSON. Unchecking restores the single Value input and drops `variants`.
  - Show the server's 400 body in the editor's existing error area.

- [ ] **Step 3: Playground.svelte.** Using `parseReason`, when `variant` is defined show a badge `variant #<i>` next to the value and the text `rule <n>`; keep the raw reason string visible.

- [ ] **Step 4: Run checks**

Run: `cd web && npm run check && npm run build`
Expected: both exit 0, no type errors.

- [ ] **Step 5: Browser smoke** (`go run .` with a fresh `BULLSHIP_DB=/tmp/m5.db`, open the printed address, log in with the admin token)
  1. Flags → create `ab-test`; open its detail → production → add rule. Tick "Gradual rollout", drag the slider to 25: the number field reads 25. Type `33.333` into the number field and save: the red 400 text mentions 2 decimals. Set 25 and save.
  2. Tick "Split into variants": the Value input disappears. Add two rows `"red"` weight 600 and `"blue"` weight 300: footer shows `Total 900 / 1000` in red and Save is disabled. Change blue to 400: Save enables; save.
  3. Playground → env production, flag `ab-test`, context `{"userId":"user-1"}`, Evaluate. Repeat with `user-2` … `user-8`: each result is either `default` or shows `rule 0` with a `variant #0`/`variant #1` badge and value `"red"`/`"blue"`; the same user gives the same result on repeat.
  4. Context `{}`: result is `default`.

- [ ] **Step 6: Commit**

```bash
git add web/src
git commit -m "feat(ui): rollout slider, variants table and Playground variant display"
```

---

### Task 6: Docs

**Files:**
- Modify: `docs/arc42.md`, `docs/superpowers/specs/2026-10-20-core-milestones-m2-m5-design.md` (M5 status line)

- [ ] **Step 1: Update `docs/arc42.md`.** Building blocks: `eval/rollout.go` (bucketing, rollout gate, variant pick, `Rule.Validate`). Runtime: evaluation order is enabled check → rules in order (conditions, segments, rollout gate, variant pick) → default. Crosscutting: deterministic bucketing, FNV-1a 32 spec, the number/boolean formatting rule, 400 validation. Glossary: Rollout, Stickiness, Variant, Bucket. ADR row: "Bucketing is FNV-1a 32 of `seed:value`, shared by server and SDK through `eval`" with consequence "changing it reshuffles every user, so it is frozen". Replace line 116 ("Not yet supported: percentage rollouts…") accordingly. Add a `ponytail:` note for hand-edited DB rows with weights ≠ 1000 falling through.

- [ ] **Step 2: Flip the spec.** In the M2–M5 spec add under the M5 heading `> **Status: IMPLEMENTED.**` and, in `eval/eval.go`, delete the stale `ponytail: no percentage rollouts` comment if still present.

- [ ] **Step 3: Run gates**

Run: `go vet ./... && go test -race ./... && cd web && npm run check && npm run build`
Expected: all pass.

- [ ] **Step 4: Commit**

```bash
git add docs eval/eval.go
git commit -m "docs: M5 rollouts and variants in arc42; flip spec status"
```
