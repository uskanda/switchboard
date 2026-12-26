package cron

import (
	"testing"
	"time"
)

func TestNext(t *testing.T) {
	const layout = "2006-01-02 15:04"
	for _, c := range []struct{ expr, from, want string }{
		{"0 3 * * *", "2026-12-26 02:59", "2026-12-26 03:00"},
		{"0 3 * * *", "2026-12-26 03:00", "2026-12-27 03:00"}, // strictly after
		{"0 3 * * *", "2026-12-31 04:00", "2027-01-01 03:00"},
		{"*/15 * * * *", "2026-12-26 10:01", "2026-12-26 10:15"},
		{"30 1-5/2 * * *", "2026-12-26 01:30", "2026-12-26 03:30"},
		{"0 9 * * 1", "2026-12-26 00:00", "2026-12-28 09:00"}, // the 26th is a Saturday
		{"0 9 * * mon-fri", "2026-12-26 00:00", "2026-12-28 09:00"},
		{"0 9 * * 7", "2026-12-26 00:00", "2026-12-27 09:00"},
		{"0 9 * * 0", "2026-12-26 00:00", "2026-12-27 09:00"},
		{"0 9 1,15 * *", "2026-12-26 00:00", "2027-01-01 09:00"},
		{"0 9 30 * mon", "2026-12-26 00:00", "2026-12-28 09:00"},  // either day field
		{"0 9 */2 * mon", "2026-12-26 00:00", "2027-01-11 09:00"}, // "*/2" starts with *: both must match
		{"0 0 1 JAN *", "2026-12-26 00:00", "2027-01-01 00:00"},
		{"0 0 29 2 *", "2026-12-26 00:00", "2028-02-29 00:00"},
	} {
		s, err := Parse(c.expr)
		if err != nil {
			t.Errorf("Parse(%q): %v", c.expr, err)
			continue
		}
		from, _ := time.Parse(layout, c.from)
		if got := s.Next(from).Format(layout); got != c.want {
			t.Errorf("%q after %s = %s, want %s", c.expr, c.from, got, c.want)
		}
	}
}

func TestNextFollowsTheClockOfTheLocation(t *testing.T) {
	s, err := Parse("0 3 * * *")
	if err != nil {
		t.Fatal(err)
	}
	jst := time.FixedZone("JST", 9*3600)
	got := s.Next(time.Date(2026, 12, 26, 17, 0, 0, 0, time.UTC).In(jst)) // 02:00 on the 27th in Japan
	if want := time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("next = %s, want %s", got, want)
	}
}

func TestNextOverSummerTime(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip(err)
	}
	s, _ := Parse("30 2 * * *")
	// 2026-03-08 has no 02:30: the check still fires once that day.
	at := s.Next(time.Date(2026, 3, 8, 0, 0, 0, 0, ny))
	if at.Day() != 8 || s.Next(at).Day() != 9 {
		t.Fatalf("fires at %s, then %s", at, s.Next(at))
	}
	// 2026-11-01 shows 01:30 twice: it fires once.
	s, _ = Parse("30 1 * * *")
	at = s.Next(time.Date(2026, 11, 1, 0, 0, 0, 0, ny))
	if at.Day() != 1 || s.Next(at).Day() != 2 {
		t.Fatalf("fires at %s, then %s", at, s.Next(at))
	}
}

func TestParseRefuses(t *testing.T) {
	for _, expr := range []string{"", "0 3 * *", "0 3 * * * *", "@daily", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *",
		"* * * * 8", "5/10 * * * *", "*/0 * * * *", "5-1 * * * *", "a * * * *", "1,, * * * *", "0 0 30 2 *", "-1 * * * *"} {
		if _, err := Parse(expr); err == nil {
			t.Errorf("Parse(%q) succeeded", expr)
		}
	}
}
