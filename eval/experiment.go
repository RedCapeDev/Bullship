package eval

import "encoding/json"

const noRule = -1

type Experiment struct {
	Key      string   `json:"key"`
	Rule     int      `json:"rule"`
	UnitAttr string   `json:"unit_attr"`
	Metrics  []string `json:"metrics"`
}

type Assignment struct {
	Experiment string
	Unit       string
	Variant    int
}

func (c *Config) EvaluateAssigned(key string, ctx map[string]any) (json.RawMessage, string, *Assignment, bool) {
	f, ok := c.Flags[key]
	if !ok {
		return nil, "", nil, false
	}
	value, reason, rule, variant := f.decide(ctx, c.Segments)
	e := f.Experiment
	if e == nil || variant == noVariant || rule != e.Rule {
		return value, reason, nil, true
	}
	unit, ok := e.Unit(ctx)
	if !ok {
		return value, reason, nil, true
	}
	return value, reason, &Assignment{Experiment: e.Key, Unit: unit, Variant: variant}, true
}

func (e *Experiment) Unit(ctx map[string]any) (string, bool) {
	return stickyValue(ctx[e.UnitAttr])
}

func (f Flag) VariantFor(rule int, unit string) (int, bool) {
	if rule < 0 || rule >= len(f.Rules) || unit == "" {
		return noVariant, false
	}
	return f.Rules[rule].variantFor(f.Key, unit)
}
