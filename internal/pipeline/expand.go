package pipeline

import (
	"regexp"
	"strings"
)

type Vars struct {
	Params  map[string]string
	RunID   string
	Outputs map[string]map[string]string
}

var (
	varRef    = regexp.MustCompile(`\$\{([^}]*)\}`)
	varAccept = regexp.MustCompile(`^(?:param\.([A-Za-z0-9_-]+)|(run\.id)|steps\.([A-Za-z0-9_-]+)\.output\.([A-Za-z0-9_-]+))$`)
)

func Expand(s string, v Vars) (string, error) {
	var err error
	out := varRef.ReplaceAllStringFunc(s, func(ref string) string {
		if err != nil {
			return ref
		}
		name := ref[2 : len(ref)-1]
		m := varAccept.FindStringSubmatch(name)
		switch {
		case m == nil:
			err = invalid("unknown variable ${%s}", name)
		case m[2] != "":
			return v.RunID
		case m[1] != "":
			val, ok := v.Params[m[1]]
			if !ok {
				err = invalid("unknown variable ${%s}", name)
			}
			return val
		case v.Outputs == nil:
			return ref
		default:
			val, ok := v.Outputs[m[3]][m[4]]
			if !ok {
				err = invalid("unknown variable ${%s}", name)
			}
			return val
		}
		return ref
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

func ExpandParams(p map[string]any, v Vars) (map[string]any, error) {
	out := make(map[string]any, len(p))
	for k, val := range p {
		x, err := expandValue(val, v)
		if err != nil {
			return nil, err
		}
		out[k] = x
	}
	return out, nil
}

func expandValue(val any, v Vars) (any, error) {
	switch x := val.(type) {
	case string:
		if !strings.Contains(x, "${") {
			return x, nil
		}
		return Expand(x, v)
	case map[string]any:
		return ExpandParams(x, v)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			var err error
			if out[i], err = expandValue(item, v); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	return val, nil
}
