package cron

import (
	"strings"
	"testing"
	"time"
)

func at(t *testing.T, loc *time.Location, s string) time.Time {
	t.Helper()
	v, err := time.ParseInLocation("2006-01-02 15:04:05", s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestNextTable(t *testing.T) {
	utc := time.UTC
	cases := []struct{ expr, from, want string }{
		{"* * * * *", "2026-03-10 12:00:00", "2026-03-10 12:01:00"},
		{"* * * * *", "2026-03-10 12:00:59", "2026-03-10 12:01:00"},
		{"*/15 * * * *", "2026-03-10 12:07:00", "2026-03-10 12:15:00"},
		{"*/15 * * * *", "2026-03-10 12:45:00", "2026-03-10 13:00:00"},
		{"30 2 * * *", "2026-03-10 02:30:00", "2026-03-11 02:30:00"},
		{"0 9 * * 1-5", "2026-03-13 10:00:00", "2026-03-16 09:00:00"}, // Friday -> Monday
		{"0 9 * * mon,wed", "2026-03-10 10:00:00", "2026-03-11 09:00:00"},
		{"0 0 1 * *", "2026-03-10 00:00:00", "2026-04-01 00:00:00"},
		{"0 0 1 jan *", "2026-03-10 00:00:00", "2027-01-01 00:00:00"},
		{"0 0 29 2 *", "2026-03-10 00:00:00", "2028-02-29 00:00:00"},
		{"5/20 * * * *", "2026-03-10 12:00:00", "2026-03-10 12:05:00"},
		{"5/20 * * * *", "2026-03-10 12:06:00", "2026-03-10 12:25:00"},
		{"10-20/5 8 * * *", "2026-03-10 08:11:00", "2026-03-10 08:15:00"},
		{"0 12 * * 7", "2026-03-10 00:00:00", "2026-03-15 12:00:00"}, // 7 = Sunday
		{"0 12 * * 0", "2026-03-10 00:00:00", "2026-03-15 12:00:00"},
		{"0 0 13 * 5", "2026-03-10 00:00:00", "2026-03-13 00:00:00"}, // day-of-month OR day-of-week (Fri 13th)
		// A field that starts with "*" is still a restriction when it has a step: Vixie ANDs the two.
		{"0 9 * * */2", "2026-03-10 10:00:00", "2026-03-12 09:00:00"}, // Tue -> Thu (Sun, Tue, Thu, Sat), not Wed
		{"0 9 */2 * 1", "2026-03-10 00:00:00", "2026-03-23 09:00:00"}, // a Monday on an odd day: not 03-16
		{"@hourly", "2026-03-10 12:30:00", "2026-03-10 13:00:00"},
		{"@daily", "2026-03-10 12:30:00", "2026-03-11 00:00:00"},
		{"@midnight", "2026-12-31 23:59:00", "2027-01-01 00:00:00"},
		{"@weekly", "2026-03-10 12:30:00", "2026-03-15 00:00:00"},
		{"@monthly", "2026-12-15 00:00:00", "2027-01-01 00:00:00"},
		{"@yearly", "2026-03-10 00:00:00", "2027-01-01 00:00:00"},
		{"  0   6 * * *  ", "2026-03-10 00:00:00", "2026-03-10 06:00:00"},
	}
	for _, c := range cases {
		s, err := Parse(c.expr)
		if err != nil {
			t.Errorf("Parse(%q): %v", c.expr, err)
			continue
		}
		got := s.Next(at(t, utc, c.from))
		if want := at(t, utc, c.want); !got.Equal(want) {
			t.Errorf("%q after %s = %s, want %s", c.expr, c.from, got.Format("2006-01-02 15:04:05"), c.want)
		}
	}
}

func TestParseInvalid(t *testing.T) {
	for _, expr := range []string{
		"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * 32 * *", "* * * 13 *", "* * * * 8",
		"a * * * *", "*/0 * * * *", "*/x * * * *", "5-1 * * * *", "1,,2 * * * *", "1, * * * *", "-5 * * * *", "+5 * * * *",
		"@reboot", "@sometimes", "* * * foo *", "* * 30 2 *", "* * 31 4 *", "1-2-3 * * * *", "*/ * * * *",
	} {
		if _, err := Parse(expr); err == nil {
			t.Errorf("Parse(%q) accepted", expr)
		}
	}
	_, err := Parse("61 * * * *")
	if err == nil || !strings.Contains(err.Error(), "minuto") {
		t.Errorf("error should name the field, got %v", err)
	}
}

// Every minute of a day with a daylight saving change is matched exactly the number of times the
// wall clock allows, and a fixed time never fires twice.
func TestDSTSpringForward(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("sem tzdata:", err)
	}
	// 2026-03-08: 02:00-03:00 does not exist.
	daily, _ := Parse("30 2 * * *")
	n := daily.Next(at(t, ny, "2026-03-08 01:00:00"))
	if n.Before(at(t, ny, "2026-03-08 03:00:00")) || n.After(at(t, ny, "2026-03-08 04:00:00")) {
		t.Fatalf("skipped time ran at %s, want right after the jump", n)
	}
	if again := daily.Next(n); again.Day() != 9 || again.Hour() != 2 || again.Minute() != 30 {
		t.Errorf("after the catch-up the next run is %s, want 03-09 02:30", again)
	}
	// An ordinary day keeps wall-clock time (02:30 local, not a fixed number of hours later).
	if n := daily.Next(at(t, ny, "2026-03-09 02:30:00")); n.Day() != 10 || n.Hour() != 2 {
		t.Errorf("next after 03-09 = %s", n)
	}
	// Count every-30-minutes runs over the day: each only once, none lost except by the jump.
	every, _ := Parse("*/30 * * * *")
	count := 0
	for c := every.Next(at(t, ny, "2026-03-07 23:59:00")); c.Before(at(t, ny, "2026-03-09 00:00:00")); c = every.Next(c) {
		count++
		if count > 100 {
			t.Fatal("runaway")
		}
	}
	if count != 46 { // 48 half hours; 02:00 and 02:30 collapse into the single run right after the jump, 03:00 is that same instant
		t.Errorf("runs on the spring day: %d, want 46", count)
	}
}

func TestDSTFallBack(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("sem tzdata:", err)
	}
	// 2026-11-01: 01:00-02:00 happens twice (EDT then EST).
	daily, _ := Parse("30 1 * * *")
	first := daily.Next(at(t, ny, "2026-11-01 00:00:00"))
	if first.Hour() != 1 || first.Minute() != 30 {
		t.Fatalf("first = %s", first)
	}
	_, off := first.Zone()
	if off != -4*3600 {
		t.Errorf("fired on the second 01:30 (offset %d), want the first (EDT)", off)
	}
	// Asking from the repeated hour must not return the first occurrence again.
	second := first.Add(time.Hour) // 01:30 EST
	if h := second.Hour(); h != 1 {
		t.Fatalf("test setup: %s", second)
	}
	if n := daily.Next(second); n.Day() != 2 {
		t.Errorf("Next from the repeated 01:30 = %s, want the next day", n)
	}
	if n := daily.Next(first); n.Day() != 2 {
		t.Errorf("Next from the first 01:30 = %s, want the next day", n)
	}
	// Hourly: never twice for the same wall minute, strictly increasing.
	hourly, _ := Parse("0 * * * *")
	prev := at(t, ny, "2026-11-01 00:00:00")
	seen := map[string]bool{}
	for range 30 {
		n := hourly.Next(prev)
		if !n.After(prev) {
			t.Fatalf("not increasing: %s then %s", prev, n)
		}
		key := n.Format(time.RFC3339)
		if seen[key] {
			t.Fatalf("%s twice", key)
		}
		seen[key] = true
		prev = n
	}
}

func TestStringKeepsExpression(t *testing.T) {
	s, _ := Parse("@daily")
	if s.String() != "@daily" {
		t.Errorf("String = %q", s.String())
	}
}
