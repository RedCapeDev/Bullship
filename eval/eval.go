package eval

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
)

type Condition struct {
	Attr  string `json:"attr"`
	Op    string `json:"op"` // eq, neq, in, contains, gt, lt
	Value any    `json:"value"`
}

type Rule struct {
	Conditions []Condition     `json:"conditions"` // AND
	Segments   []string        `json:"segments,omitempty"`
	Value      json.RawMessage `json:"value"`
	Rollout    *Rollout        `json:"rollout,omitempty"`
	Variants   []Variant       `json:"variants,omitempty"`
}

type Segment struct {
	Key        string      `json:"key"`
	Conditions []Condition `json:"conditions"`
}

type Flag struct {
	Key         string          `json:"key"`
	Description string          `json:"description"`
	Enabled     bool            `json:"enabled"`
	Default     json.RawMessage `json:"default"` // any JSON: bool, string, number, object
	Rules       []Rule          `json:"rules"`   // first match wins
	Experiment  *Experiment     `json:"experiment,omitempty"`
}

func (c Condition) match(ctx map[string]any) bool {
	got, ok := ctx[c.Attr]
	if !ok {
		return false
	}
	// reflect.DeepEqual, not ==: comparing two JSON arrays or objects with == panics.
	switch c.Op {
	case "eq":
		return reflect.DeepEqual(got, c.Value)
	case "neq":
		return !reflect.DeepEqual(got, c.Value)
	case "in":
		list, _ := c.Value.([]any)
		for _, v := range list {
			if reflect.DeepEqual(v, got) {
				return true
			}
		}
	case "contains":
		g, ok1 := got.(string)
		v, ok2 := c.Value.(string)
		return ok1 && ok2 && strings.Contains(g, v)
	case "gt", "lt":
		g, ok1 := got.(float64)
		v, ok2 := c.Value.(float64)
		return ok1 && ok2 && (c.Op == "gt" && g > v || c.Op == "lt" && g < v)
	}
	return false
}

func (r Rule) matches(ctx map[string]any, segments map[string]Segment) bool {
	for _, c := range r.Conditions {
		if !c.match(ctx) {
			return false
		}
	}
	for _, key := range r.Segments {
		segment, ok := segments[key]
		if !ok {
			return false
		}
		for _, c := range segment.Conditions {
			if !c.match(ctx) {
				return false
			}
		}
	}
	return true
}

// Evaluate returns the value for ctx and why it was chosen.
// ponytail: no percentage rollouts / regex / semver ops yet; add as new Condition ops.
func (f Flag) Evaluate(ctx map[string]any) (json.RawMessage, string) {
	return f.evaluate(ctx, nil)
}

func (f Flag) evaluate(ctx map[string]any, segments map[string]Segment) (json.RawMessage, string) {
	value, reason, _, _ := f.decide(ctx, segments)
	return value, reason
}

func (f Flag) decide(ctx map[string]any, segments map[string]Segment) (value json.RawMessage, reason string, rule, variant int) {
	if !f.Enabled {
		return f.Default, "disabled", noRule, noVariant
	}
	for i, r := range f.Rules {
		if !r.matches(ctx, segments) {
			continue
		}
		if value, variant, ok := r.pick(f.Key, ctx); ok {
			reason := "rule:" + strconv.Itoa(i)
			if variant != noVariant {
				reason += ":variant:" + strconv.Itoa(variant)
			}
			return value, reason, i, variant
		}
	}
	return f.Default, "default", noRule, noVariant
}
