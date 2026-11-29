package timers

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrPast is a requested moment that has already gone by.
var ErrPast = errors.New("that time has already passed")

var (
	durationPart = regexp.MustCompile(`^(\d+(?:\.\d+)?|an?|one)\s*(seconds?|secs?|s|minutes?|mins?|m|hours?|hrs?|h)\b`)
	clockTime    = regexp.MustCompile(`^(\d{1,2})(?::(\d{2}))?\s*(am|pm|a\.m\.|p\.m\.)?$`)
	isoDate      = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})(?:[ t]+(.+))?$`)
)

// ParseIn reads a timer length such as "10m", "1h30m", "90s", "2 hours" or
// "1 hour and 30 minutes".
func ParseIn(s string) (time.Duration, error) {
	text := normalize(s)
	if text == "" {
		return 0, fmt.Errorf("no length given")
	}
	if d, err := time.ParseDuration(strings.ReplaceAll(text, " ", "")); err == nil {
		if d <= 0 {
			return 0, fmt.Errorf("%q is not a length of time", s)
		}
		return d, nil
	}
	text = strings.ReplaceAll(text, "half an hour", "30 minutes")
	var total time.Duration
	for rest := text; rest != ""; {
		rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "and "))
		m := durationPart.FindStringSubmatch(rest)
		if m == nil {
			return 0, fmt.Errorf("couldn't read %q as a length of time", s)
		}
		n := 1.0
		if m[1] != "a" && m[1] != "an" && m[1] != "one" {
			n, _ = strconv.ParseFloat(m[1], 64)
		}
		total += time.Duration(n * float64(unitOf(m[2])))
		rest = rest[len(m[0]):]
	}
	if total <= 0 {
		return 0, fmt.Errorf("%q is not a length of time", s)
	}
	return total, nil
}

func unitOf(word string) time.Duration {
	switch word[0] {
	case 'h':
		return time.Hour
	case 'm':
		return time.Minute
	}
	return time.Second
}

// ParseAt reads a local moment: a clock time such as "15:00", "3pm" or
// "3:30 pm", meaning the next time that clock time comes round; one with
// "today" or "tomorrow"; or a date and time such as "2026-11-30 09:00". It is
// read in loc, relative to now.
func ParseAt(s string, now time.Time, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.Local
	}
	now = now.In(loc)
	text := strings.TrimPrefix(normalize(s), "at ")
	if text == "" {
		return time.Time{}, fmt.Errorf("no time given")
	}
	unreadable := fmt.Errorf("couldn't read %q as a time", s)
	if m := isoDate.FindStringSubmatch(text); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		h, mi := 0, 0
		if m[4] != "" {
			var ok bool
			if h, mi, ok = parseClock(strings.TrimPrefix(m[4], "at ")); !ok {
				return time.Time{}, unreadable
			}
		}
		at := wallTime(y, time.Month(mo), d, h, mi, loc)
		if at.Year() != y || at.Month() != time.Month(mo) || at.Day() != d {
			return time.Time{}, unreadable
		}
		return future(at, now)
	}
	offset, fixedDay := 0, false
	for word, days := range map[string]int{"tomorrow": 1, "today": 0, "tonight": 0} {
		switch {
		case strings.HasPrefix(text, word+" "):
			text, offset, fixedDay = strings.TrimSpace(strings.TrimPrefix(text, word+" ")), days, true
		case strings.HasSuffix(text, " "+word):
			text, offset, fixedDay = strings.TrimSpace(strings.TrimSuffix(text, " "+word)), days, true
		}
	}
	text = strings.TrimPrefix(text, "at ")
	h, mi, ok := parseClock(text)
	if !ok {
		return time.Time{}, unreadable
	}
	at := wallTime(now.Year(), now.Month(), now.Day()+offset, h, mi, loc)
	if fixedDay {
		return future(at, now)
	}
	if !at.After(now) {
		at = wallTime(now.Year(), now.Month(), now.Day()+1, h, mi, loc)
	}
	return at, nil
}

// wallTime is that clock time on that day. A clock time the day skips, in
// the hour clocks go forward, is read on the new offset: 2:30 becomes 3:30,
// never an hour early.
func wallTime(year int, month time.Month, day, hour, minute int, loc *time.Location) time.Time {
	at := time.Date(year, month, day, hour, minute, 0, 0, loc)
	if at.Hour() != hour || at.Minute() != minute {
		_, before := at.Zone()
		if _, after := at.Add(3 * time.Hour).Zone(); after > before {
			at = at.Add(time.Duration(after-before) * time.Second)
		}
	}
	return at
}

func future(at, now time.Time) (time.Time, error) {
	if !at.After(now) {
		return time.Time{}, ErrPast
	}
	return at, nil
}

// parseClock reads "15:00", "3pm", "3:30 pm", "noon" or "midnight". A bare
// hour is refused: "3" could be either 3 o'clock.
func parseClock(text string) (hour, minute int, ok bool) {
	switch text {
	case "noon", "midday":
		return 12, 0, true
	case "midnight":
		return 0, 0, true
	}
	m := clockTime.FindStringSubmatch(text)
	if m == nil || (m[2] == "" && m[3] == "") {
		return 0, 0, false
	}
	hour, _ = strconv.Atoi(m[1])
	if m[2] != "" {
		minute, _ = strconv.Atoi(m[2])
	}
	if minute > 59 {
		return 0, 0, false
	}
	switch strings.ReplaceAll(m[3], ".", "") {
	case "am":
		if hour < 1 || hour > 12 {
			return 0, 0, false
		}
		hour %= 12
	case "pm":
		if hour < 1 || hour > 12 {
			return 0, 0, false
		}
		hour = hour%12 + 12
	default:
		if hour > 23 {
			return 0, 0, false
		}
	}
	return hour, minute, true
}

func normalize(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, ",", " ")
	return strings.Join(strings.Fields(s), " ")
}
