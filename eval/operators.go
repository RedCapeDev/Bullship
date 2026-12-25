package eval

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	maxRegexPatternBytes = 256
	maxRegexValueBytes   = 4096
	maxCachedRegexes     = 1000
)

type operator struct {
	check func(value any) error
	match func(got, value any) bool
}

func operatorFor(name string) (operator, bool) {
	switch name {
	case "eq":
		return operator{check: acceptAny, match: func(got, value any) bool { return reflect.DeepEqual(got, value) }}, true
	case "neq":
		return operator{check: acceptAny, match: func(got, value any) bool { return !reflect.DeepEqual(got, value) }}, true
	case "in":
		return operator{check: acceptAny, match: matchIn}, true
	case "contains":
		return operator{check: acceptAny, match: matchContains}, true
	case "gt":
		return operator{check: acceptAny, match: matchNumber(func(g, v float64) bool { return g > v })}, true
	case "lt":
		return operator{check: acceptAny, match: matchNumber(func(g, v float64) bool { return g < v })}, true
	case "semver_eq":
		return semverOperator(func(c int) bool { return c == 0 }), true
	case "semver_gt":
		return semverOperator(func(c int) bool { return c > 0 }), true
	case "semver_lt":
		return semverOperator(func(c int) bool { return c < 0 }), true
	case "semver_gte":
		return semverOperator(func(c int) bool { return c >= 0 }), true
	case "semver_lte":
		return semverOperator(func(c int) bool { return c <= 0 }), true
	case "regex":
		return operator{check: checkRegexOperand, match: matchRegex}, true
	}
	return operator{}, false
}

func acceptAny(any) error { return nil }

func matchIn(got, value any) bool {
	list, _ := value.([]any)
	for _, v := range list {
		if reflect.DeepEqual(v, got) {
			return true
		}
	}
	return false
}

func matchContains(got, value any) bool {
	g, ok1 := got.(string)
	v, ok2 := value.(string)
	return ok1 && ok2 && strings.Contains(g, v)
}

func matchNumber(cmp func(g, v float64) bool) func(got, value any) bool {
	return func(got, value any) bool {
		g, ok1 := got.(float64)
		v, ok2 := value.(float64)
		return ok1 && ok2 && cmp(g, v)
	}
}

func (c Condition) Validate() error {
	op, ok := operatorFor(c.Op)
	if !ok {
		return fmt.Errorf("operator %q is not supported", c.Op)
	}
	return op.check(c.Value)
}

func (c Condition) checkOperand() error {
	op, ok := operatorFor(c.Op)
	if !ok {
		return nil
	}
	return op.check(c.Value)
}

func (c Condition) checkCanMatch() error {
	if c.Attr == "" {
		return errors.New("a condition has no attr")
	}
	if err := c.Validate(); err != nil {
		return fmt.Errorf("%w (attribute %q)", err, c.Attr)
	}
	ok, needs := true, ""
	switch c.Op {
	case "in":
		_, ok = c.Value.([]any)
		needs = "a list"
	case "contains":
		_, ok = c.Value.(string)
		needs = "a string"
	case "gt", "lt":
		_, ok = c.Value.(float64)
		needs = "a number"
	}
	if !ok {
		return fmt.Errorf("operator %q needs %s as value (attribute %q)", c.Op, needs, c.Attr)
	}
	return nil
}

func CheckNewConditions(next, stored []Condition) error {
	for _, c := range next {
		known := slices.ContainsFunc(stored, func(s Condition) bool { return reflect.DeepEqual(s, c) })
		if known {
			continue
		}
		if err := c.checkCanMatch(); err != nil {
			return err
		}
	}
	return nil
}

func CheckNewRules(next, stored []Rule) error {
	var conditions []Condition
	for _, rule := range stored {
		conditions = append(conditions, rule.Conditions...)
	}
	for i, rule := range next {
		if err := CheckNewConditions(rule.Conditions, conditions); err != nil {
			return fmt.Errorf("rule %d: %w", i+1, err)
		}
	}
	return nil
}

type version struct {
	core [3]string
	pre  []string
}

func semverOperator(accept func(cmp int) bool) operator {
	return operator{
		check: func(value any) error {
			_, err := operandVersion(value)
			return err
		},
		match: func(got, value any) bool {
			g, ok := got.(string)
			if !ok {
				return false
			}
			gv, err := parseVersion(g)
			if err != nil {
				return false
			}
			wv, err := operandVersion(value)
			if err != nil {
				return false
			}
			return accept(compareVersions(gv, wv))
		},
	}
}

func operandVersion(value any) (version, error) {
	s, ok := value.(string)
	if !ok {
		return version{}, fmt.Errorf("semver operand must be a string")
	}
	v, err := parseVersion(s)
	if err != nil {
		return version{}, fmt.Errorf("semver operand %q: %v", s, err)
	}
	return v, nil
}

func parseVersion(s string) (version, error) {
	var v version
	s = strings.TrimPrefix(s, "v")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		if err := checkIdentifiers(s[i+1:], false); err != nil {
			return version{}, fmt.Errorf("build metadata: %v", err)
		}
		s = s[:i]
	}
	if i := strings.IndexByte(s, '-'); i >= 0 {
		if err := checkIdentifiers(s[i+1:], true); err != nil {
			return version{}, fmt.Errorf("prerelease: %v", err)
		}
		v.pre = strings.Split(s[i+1:], ".")
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) > 3 {
		return version{}, fmt.Errorf("too many numeric parts")
	}
	for i := range v.core {
		v.core[i] = "0"
	}
	for i, p := range parts {
		if !isDigits(p) {
			return version{}, fmt.Errorf("numeric part %q is not a number", p)
		}
		if len(p) > 1 && p[0] == '0' {
			return version{}, fmt.Errorf("numeric part %q has a leading zero", p)
		}
		v.core[i] = p
	}
	return v, nil
}

func checkIdentifiers(s string, numericNoZeros bool) error {
	for _, id := range strings.Split(s, ".") {
		if id == "" {
			return fmt.Errorf("empty identifier in %q", s)
		}
		for i := 0; i < len(id); i++ {
			if !isIdentifierByte(id[i]) {
				return fmt.Errorf("identifier %q has an invalid character", id)
			}
		}
		if numericNoZeros && isDigits(id) && len(id) > 1 && id[0] == '0' {
			return fmt.Errorf("numeric identifier %q has a leading zero", id)
		}
	}
	return nil
}

func isIdentifierByte(b byte) bool {
	return b == '-' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func compareVersions(a, b version) int {
	for i := range a.core {
		if c := compareNumeric(a.core[i], b.core[i]); c != 0 {
			return c
		}
	}
	return comparePrerelease(a.pre, b.pre)
}

func compareNumeric(a, b string) int {
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

func comparePrerelease(a, b []string) int {
	switch {
	case len(a) == 0 && len(b) == 0:
		return 0
	case len(a) == 0:
		return 1
	case len(b) == 0:
		return -1
	}
	for i := 0; i < len(a) && i < len(b); i++ {
		an, bn := isDigits(a[i]), isDigits(b[i])
		var c int
		switch {
		case an && bn:
			c = compareNumeric(a[i], b[i])
		case an:
			c = -1
		case bn:
			c = 1
		default:
			c = strings.Compare(a[i], b[i])
		}
		if c != 0 {
			return c
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	}
	return 0
}

func checkRegexOperand(value any) error {
	pattern, ok := value.(string)
	if !ok {
		return fmt.Errorf("regex pattern must be a string")
	}
	if len(pattern) > maxRegexPatternBytes {
		return fmt.Errorf("regex pattern must be at most %d bytes", maxRegexPatternBytes)
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return fmt.Errorf("regex pattern is invalid: %v", err)
	}
	return nil
}

func matchRegex(got, value any) bool {
	g, ok := got.(string)
	if !ok || len(g) > maxRegexValueBytes {
		return false
	}
	pattern, ok := value.(string)
	if !ok || len(pattern) > maxRegexPatternBytes {
		return false
	}
	re := compiledRegex(pattern)
	return re != nil && re.MatchString(g)
}

var regexCache atomic.Pointer[map[string]*regexp.Regexp]

var regexCacheMu sync.Mutex

func compiledRegex(pattern string) *regexp.Regexp {
	cur := regexCache.Load()
	if cur != nil {
		if re, ok := (*cur)[pattern]; ok {
			return re
		}
	}
	regexCacheMu.Lock()
	defer regexCacheMu.Unlock()
	cur = regexCache.Load()
	if cur != nil {
		if re, ok := (*cur)[pattern]; ok {
			return re
		}
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		re = nil
	}
	var next map[string]*regexp.Regexp
	if cur == nil || len(*cur) >= maxCachedRegexes {
		next = make(map[string]*regexp.Regexp, 1)
	} else {
		next = make(map[string]*regexp.Regexp, len(*cur)+1)
		for k, v := range *cur {
			next[k] = v
		}
	}
	next[pattern] = re
	regexCache.Store(&next)
	return re
}
