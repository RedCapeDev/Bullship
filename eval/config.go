package eval

import (
	"encoding/json"
)

// Config is an immutable snapshot of one environment's flags.
type Config struct {
	Version  int64              `json:"version"`
	Flags    map[string]Flag    `json:"flags"`
	Segments map[string]Segment `json:"segments"`
}

// Evaluate returns the value, reason and ok for a single flag.
// An unknown flag returns (nil, "", false).
func (c *Config) Evaluate(key string, ctx map[string]any) (json.RawMessage, string, bool) {
	f, ok := c.Flags[key]
	if !ok {
		return nil, "", false
	}
	v, reason := f.evaluate(ctx, c.Segments)
	return v, reason, true
}

// EvaluateAll evaluates every flag in the snapshot.
func (c *Config) EvaluateAll(ctx map[string]any) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(c.Flags))
	for k, f := range c.Flags {
		out[k], _ = f.evaluate(ctx, c.Segments)
	}
	return out
}
