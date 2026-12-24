package eval

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
)

type Rollout struct {
	Percent    float64 `json:"percent"`
	Stickiness string  `json:"stickiness,omitempty"`
}

type Variant struct {
	Value  json.RawMessage `json:"value"`
	Weight int             `json:"weight"`
}

const (
	defaultStickiness = "userId"
	noVariant         = -1
)

func bucket(seed, value string, n uint32) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(seed); i++ {
		h = (h ^ uint32(seed[i])) * 16777619
	}
	h = (h ^ ':') * 16777619
	for i := 0; i < len(value); i++ {
		h = (h ^ uint32(value[i])) * 16777619
	}
	return fmix32(h) % n
}

func fmix32(h uint32) uint32 {
	h ^= h >> 16
	h *= 0x85ebca6b
	h ^= h >> 13
	h *= 0xc2b2ae35
	return h ^ h>>16
}

func rolloutThreshold(percent float64) uint32 {
	return uint32(math.Round(percent * 100))
}

func stickyValue(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, x != ""
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 32), true
	case int:
		return strconv.Itoa(x), true
	case int64:
		return strconv.FormatInt(x, 10), true
	case bool:
		if x {
			return "true", true
		}
		return "false", true
	default:
		return "", false
	}
}

func (r Rule) Validate() error {
	for _, c := range r.Conditions {
		if err := c.checkOperand(); err != nil {
			return err
		}
	}
	if r.Rollout != nil {
		p := r.Rollout.Percent
		if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 100 {
			return fmt.Errorf("rollout.percent must be 0-100 with at most 2 decimals")
		}
		if math.Abs(p*100-math.Round(p*100)) > 1e-6 {
			return fmt.Errorf("rollout.percent must be 0-100 with at most 2 decimals")
		}
	}
	if len(r.Variants) != 0 {
		total := 0
		for _, variant := range r.Variants {
			if variant.Weight < 0 {
				return fmt.Errorf("variant weights must sum to 1000")
			}
			if len(variant.Value) == 0 {
				return fmt.Errorf("variant value must not be empty")
			}
			total += variant.Weight
		}
		if total != 1000 {
			return fmt.Errorf("variant weights must sum to 1000, got %d", total)
		}
		if len(r.Value) != 0 && string(r.Value) != "null" {
			return fmt.Errorf("value must be empty when variants are set")
		}
	}
	return nil
}

func (r Rule) UnitAttr() string {
	if r.Rollout != nil && r.Rollout.Stickiness != "" {
		return r.Rollout.Stickiness
	}
	return defaultStickiness
}

func (r Rule) pick(flagKey string, ctx map[string]any) (json.RawMessage, int, bool) {
	if r.Rollout == nil && len(r.Variants) == 0 {
		return r.Value, noVariant, true
	}
	unit, known := stickyValue(ctx[r.UnitAttr()])
	if r.Rollout != nil {
		threshold := rolloutThreshold(r.Rollout.Percent)
		if threshold == 0 || !known || bucket(flagKey, unit, 10000) >= threshold {
			return nil, noVariant, false
		}
	}
	if len(r.Variants) == 0 {
		return r.Value, noVariant, true
	}
	if !known {
		return nil, noVariant, false
	}
	i, ok := r.variantFor(flagKey, unit)
	if !ok {
		return nil, noVariant, false
	}
	return r.Variants[i].Value, i, true
}

func (r Rule) variantFor(flagKey, unit string) (int, bool) {
	n := bucket(flagKey+":variant", unit, 1000)
	total := 0
	for i, variant := range r.Variants {
		total += variant.Weight
		if n < uint32(total) {
			return i, true
		}
	}
	return noVariant, false
}
