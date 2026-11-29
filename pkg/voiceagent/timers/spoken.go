package timers

import (
	"fmt"
	"strings"
	"time"
)

// SpokenLength says a length the way a person would: "10 minutes",
// "1 hour 30 minutes", "45 seconds". Seconds are dropped from an hour or
// more.
func SpokenLength(d time.Duration) string {
	if d < time.Second {
		d = time.Second
	}
	if d >= time.Hour {
		d = d.Round(time.Minute)
	} else {
		d = d.Round(time.Second)
	}
	h, m, s := int(d/time.Hour), int(d%time.Hour/time.Minute), int(d%time.Minute/time.Second)
	var parts []string
	if h > 0 {
		parts = append(parts, plural(h, "hour"))
	}
	if m > 0 {
		parts = append(parts, plural(m, "minute"))
	}
	if s > 0 {
		parts = append(parts, plural(s, "second"))
	}
	return strings.Join(parts, " ")
}

// SpokenClock says when t is, from now: "3:00 PM", "3:00 PM tomorrow", or
// "Monday 30 November at 9:00 AM".
func SpokenClock(t, now time.Time) string {
	t = t.In(now.Location())
	clock := t.Format("3:04 PM")
	ty, tm, td := t.Date()
	ny, nm, nd := now.Date()
	switch {
	case ty == ny && tm == nm && td == nd:
		return clock
	case time.Date(ny, nm, nd+1, 0, 0, 0, 0, now.Location()).Format(time.DateOnly) == t.Format(time.DateOnly):
		return clock + " tomorrow"
	case ty == ny:
		return t.Format("Monday 2 January") + " at " + clock
	}
	return t.Format("Monday 2 January 2006") + " at " + clock
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}
