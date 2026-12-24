package eval

import "encoding/json"

const (
	OutcomeMatched    = "matched"
	OutcomeConditions = "conditions"
	OutcomeRollout    = "rollout"
	OutcomeNotReached = "not_reached"
)

type Explanation struct {
	Value   json.RawMessage   `json:"value"`
	Reason  string            `json:"reason"`
	Enabled bool              `json:"enabled"`
	Rules   []RuleExplanation `json:"rules"`
}

type RuleExplanation struct {
	Outcome         string                 `json:"outcome"`
	Conditions      []ConditionExplanation `json:"conditions"`
	MissingSegments []string               `json:"missing_segments,omitempty"`
	Rollout         *RolloutExplanation    `json:"rollout,omitempty"`
}

type ConditionExplanation struct {
	Attr      string `json:"attr"`
	Op        string `json:"op"`
	Expected  any    `json:"expected"`
	Actual    any    `json:"actual"`
	Missing   bool   `json:"missing"`
	Matched   bool   `json:"matched"`
	Segment   string `json:"segment,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type RolloutExplanation struct {
	Attr    string   `json:"attr"`
	Missing bool     `json:"missing"`
	Bucket  *float64 `json:"bucket,omitempty"`
	Limit   *float64 `json:"limit,omitempty"`
}

func (c *Config) Explain(key string, ctx map[string]any) (Explanation, bool) {
	f, ok := c.Flags[key]
	if !ok {
		return Explanation{}, false
	}
	value, reason, matched, _ := f.decide(ctx, c.Segments)
	out := Explanation{Value: value, Reason: reason, Enabled: f.Enabled, Rules: make([]RuleExplanation, len(f.Rules))}
	for i, r := range f.Rules {
		rule := r.explain(f.Key, ctx, c.Segments)
		switch {
		case !f.Enabled || matched != noRule && i > matched:
			rule.Outcome = OutcomeNotReached
		case i == matched:
			rule.Outcome = OutcomeMatched
		case r.matches(ctx, c.Segments):
			rule.Outcome = OutcomeRollout
		default:
			rule.Outcome = OutcomeConditions
		}
		out.Rules[i] = rule
	}
	return out, true
}

func (r Rule) explain(flagKey string, ctx map[string]any, segments map[string]Segment) RuleExplanation {
	out := RuleExplanation{Conditions: []ConditionExplanation{}}
	add := func(segment string, conditions []Condition) {
		for _, c := range conditions {
			actual, ok := ctx[c.Attr]
			out.Conditions = append(out.Conditions, ConditionExplanation{
				Attr: c.Attr, Op: c.Op, Expected: c.Value, Actual: actual,
				Missing: !ok, Matched: c.match(ctx), Segment: segment,
			})
		}
	}
	add("", r.Conditions)
	for _, key := range r.Segments {
		segment, ok := segments[key]
		if !ok {
			out.MissingSegments = append(out.MissingSegments, key)
			continue
		}
		add(key, segment.Conditions)
	}
	if r.Rollout == nil && len(r.Variants) == 0 {
		return out
	}
	unit, known := stickyValue(ctx[r.UnitAttr()])
	out.Rollout = &RolloutExplanation{Attr: r.UnitAttr(), Missing: !known}
	if r.Rollout != nil {
		limit := float64(rolloutThreshold(r.Rollout.Percent)) / 100
		out.Rollout.Limit = &limit
		if known {
			at := float64(bucket(flagKey, unit, 10000)) / 100
			out.Rollout.Bucket = &at
		}
	}
	return out
}
