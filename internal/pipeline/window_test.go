package pipeline

import (
	"testing"
	"time"
)

func TestNextOpen(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		now, days, from, to string
		open                bool
		next                string
	}{
		{"2026-12-04 16:00", "mon-fri", "09:00", "15:00", false, "2026-12-07 09:00"},
		{"2026-12-04 10:00", "mon-fri", "09:00", "15:00", true, "2026-12-04 10:00"},
		{"2026-12-05 01:00", "*", "22:00", "02:00", true, "2026-12-05 01:00"},
		{"2026-12-05 03:00", "*", "22:00", "02:00", false, "2026-12-05 22:00"},
		{"2026-12-07 01:00", "sat,sun", "22:00", "02:00", true, "2026-12-07 01:00"},
		{"2026-12-02 12:00", "fri-mon", "09:00", "10:00", false, "2026-12-04 09:00"},
	}
	for _, c := range cases {
		open, next, err := NextOpen(at(c.now), c.days, c.from, c.to)
		if err != nil {
			t.Fatalf("%v: %v", c, err)
		}
		if open != c.open || !next.Equal(at(c.next)) {
			t.Errorf("%v: got open=%v next=%v", c, open, next)
		}
	}
	for _, bad := range [][3]string{{"", "09:00", "10:00"}, {"mon-xyz", "09:00", "10:00"}, {"*", "9", "10:00"}, {"*", "09:00", "24:00"}} {
		if _, _, err := NextOpen(at("2026-12-04 16:00"), bad[0], bad[1], bad[2]); err == nil {
			t.Errorf("%v: no error", bad)
		}
	}
}
