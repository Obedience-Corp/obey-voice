package timers

import (
	"errors"
	"testing"
	"time"
	_ "time/tzdata"
)

func newYork(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestParseIn(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"10m":                   10 * time.Minute,
		"1h30m":                 90 * time.Minute,
		"90s":                   90 * time.Second,
		"2 hours":               2 * time.Hour,
		"1 hour and 30 minutes": 90 * time.Minute,
		"an hour":               time.Hour,
		"half an hour":          30 * time.Minute,
		"5 mins":                5 * time.Minute,
		"1.5 hours":             90 * time.Minute,
		" 45 Seconds ":          45 * time.Second,
	} {
		got, err := ParseIn(in)
		if err != nil || got != want {
			t.Errorf("ParseIn(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "soon", "0m", "-5m", "10 parsecs", "10 minutes later"} {
		if got, err := ParseIn(in); err == nil {
			t.Errorf("ParseIn(%q) = %v, want an error", in, got)
		}
	}
}

func TestParseAt(t *testing.T) {
	loc := newYork(t)
	// Saturday 28 November 2026, 4:20 PM.
	now := time.Date(2026, 11, 28, 16, 20, 0, 0, loc)
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 11, day, hour, minute, 0, 0, loc) }
	for in, want := range map[string]time.Time{
		"17:00":            at(28, 17, 0),
		"5pm":              at(28, 17, 0),
		"5:30 PM":          at(28, 17, 30),
		"5 p.m.":           at(28, 17, 0),
		"3pm":              at(29, 15, 0), // already passed today
		"16:20":            at(29, 16, 20),
		"at 9am":           at(29, 9, 0),
		"tomorrow 9am":     at(29, 9, 0),
		"9am tomorrow":     at(29, 9, 0),
		"tomorrow at 9:15": at(29, 9, 15),
		"today 11pm":       at(28, 23, 0),
		"noon":             at(29, 12, 0),
		"midnight":         at(29, 0, 0),
		"2026-11-30 09:00": at(30, 9, 0),
		"2026-11-30 9am":   at(30, 9, 0),
		"2026-11-30T21:45": at(30, 21, 45),
	} {
		got, err := ParseAt(in, now, loc)
		if err != nil || !got.Equal(want) {
			t.Errorf("ParseAt(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "3", "later", "25:00", "13pm", "2026-02-30 09:00", "next week"} {
		if got, err := ParseAt(in, now, loc); err == nil || errors.Is(err, ErrPast) {
			t.Errorf("ParseAt(%q) = %v, %v; want an unreadable error", in, got, err)
		}
	}
	for _, in := range []string{"today 3pm", "2026-11-28 10:00", "2025-01-01 09:00"} {
		if _, err := ParseAt(in, now, loc); !errors.Is(err, ErrPast) {
			t.Errorf("ParseAt(%q) error = %v, want ErrPast", in, err)
		}
	}
}

// Clock times are built on the calendar, not by adding 24 hours, so a
// reminder across a DST change keeps its wall-clock time. A time inside the
// spring-forward gap does not exist; it lands an hour later on the new
// offset, after now.
func TestParseAtAcrossDST(t *testing.T) {
	loc := newYork(t)
	// Saturday 7 March 2026, 10:00 EST; clocks go forward at 2:00 on the 8th.
	now := time.Date(2026, 3, 7, 10, 0, 0, 0, loc)
	got, err := ParseAt("tomorrow 9am", now, loc)
	if err != nil {
		t.Fatal(err)
	}
	if got.Hour() != 9 || got.Day() != 8 {
		t.Fatalf("tomorrow 9am = %v, want 09:00 on the 8th", got)
	}
	if gap := got.Sub(now); gap != 22*time.Hour {
		t.Fatalf("tomorrow 9am is %v away, want 22h across the change", gap)
	}

	night := time.Date(2026, 3, 8, 1, 0, 0, 0, loc)
	got, err = ParseAt("2:30am", night, loc)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 3, 8, 7, 30, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("2:30am in the gap = %v (%v UTC), want %v", got, got.UTC(), want)
	}
	if got.Hour() != 3 || got.Minute() != 30 || !got.After(night) {
		t.Fatalf("2:30am in the gap = %v, want 3:30 local, after now", got)
	}
}

func TestSpoken(t *testing.T) {
	for d, want := range map[time.Duration]string{
		10 * time.Minute:                            "10 minutes",
		90 * time.Second:                            "1 minute 30 seconds",
		time.Hour + 30*time.Minute:                  "1 hour 30 minutes",
		2*time.Hour + 10*time.Second:                "2 hours",
		45 * time.Second:                            "45 seconds",
		200 * time.Millisecond:                      "1 second",
		time.Hour + 59*time.Minute + 50*time.Second: "2 hours",
	} {
		if got := SpokenLength(d); got != want {
			t.Errorf("SpokenLength(%v) = %q, want %q", d, got, want)
		}
	}
	loc := newYork(t)
	now := time.Date(2026, 11, 28, 16, 20, 0, 0, loc)
	for at, want := range map[time.Time]string{
		time.Date(2026, 11, 28, 17, 0, 0, 0, loc): "5:00 PM",
		time.Date(2026, 11, 29, 9, 0, 0, 0, loc):  "9:00 AM tomorrow",
		time.Date(2026, 11, 30, 9, 0, 0, 0, loc):  "Monday 30 November at 9:00 AM",
		time.Date(2027, 1, 4, 9, 0, 0, 0, loc):    "Monday 4 January 2027 at 9:00 AM",
	} {
		if got := SpokenClock(at, now); got != want {
			t.Errorf("SpokenClock(%v) = %q, want %q", at, got, want)
		}
	}
}
