package pipeline

import (
	"strings"
	"time"
)

var weekdays = map[string]time.Weekday{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

func parseDays(s string) ([7]bool, error) {
	var on [7]bool
	if strings.TrimSpace(s) == "*" {
		return [7]bool{true, true, true, true, true, true, true}, nil
	}
	for _, part := range strings.Split(s, ",") {
		lo, hi, isRange := strings.Cut(strings.ToLower(strings.TrimSpace(part)), "-")
		if !isRange {
			hi = lo
		}
		a, ok1 := weekdays[lo]
		b, ok2 := weekdays[hi]
		if !ok1 || !ok2 {
			return on, invalid("window: days %q", s)
		}
		for d := a; ; d = (d + 1) % 7 {
			on[d] = true
			if d == b {
				break
			}
		}
	}
	return on, nil
}

func parseClock(s string) (time.Duration, error) {
	t, err := time.Parse("15:04", s)
	if err != nil || len(s) != 5 {
		return 0, invalid("window: time %q", s)
	}
	return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute, nil
}

func NextOpen(now time.Time, days, from, to string) (open bool, at time.Time, err error) {
	on, err := parseDays(days)
	if err != nil {
		return false, time.Time{}, err
	}
	f, err := parseClock(from)
	if err != nil {
		return false, time.Time{}, err
	}
	tt, err := parseClock(to)
	if err != nil {
		return false, time.Time{}, err
	}
	length := tt - f
	if length <= 0 {
		length += 24 * time.Hour
	}
	now = now.UTC()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	for d := -1; d <= 7; d++ {
		opens := midnight.AddDate(0, 0, d).Add(f)
		if !on[opens.Weekday()] {
			continue
		}
		if !now.Before(opens) && now.Before(opens.Add(length)) {
			return true, now, nil
		}
		if opens.After(now) {
			return false, opens, nil
		}
	}
	return false, time.Time{}, invalid("window: days %q", days)
}
