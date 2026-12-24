package tui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

const (
	// timerBarCells is the width of a timer's draining bar.
	timerBarCells = 10
	// timerScramble is how long a fired timer's name takes to resolve.
	timerScramble = 1200 * time.Millisecond
	// timerNameRunes caps a timer's name in the strip.
	timerNameRunes = 16
)

// timerUrgency is how close a timer is to coming due.
type timerUrgency int

const (
	timerCalm  timerUrgency = iota
	timerSoon               // under a minute left
	timerFinal              // the last ten seconds
)

var (
	timerLabelStyle lipgloss.Style
	timerDoneStyle  lipgloss.Style
	timerEmptyStyle lipgloss.Style
)

// buildTimerStyles rebuilds the timer strip's styles.
func buildTimerStyles() {
	timerLabelStyle = lipgloss.NewStyle().Bold(true).Foreground(colorAccent)
	timerDoneStyle = lipgloss.NewStyle().Bold(true).Foreground(colorSelect)
	timerEmptyStyle = lipgloss.NewStyle().Foreground(colorDim)
}

// timerScrambleGlyphs are what a fired timer's name cycles through before
// it resolves.
var timerScrambleGlyphs = []rune("░▒▓█<>/\\|#$%&*=+?")

func timerUrgencyAt(t events.TimerView, now time.Time) timerUrgency {
	switch left := t.DueAt.Sub(now); {
	case left <= 10*time.Second:
		return timerFinal
	case left <= time.Minute:
		return timerSoon
	}
	return timerCalm
}

// timerStyleAt colours a timer by urgency: the accent, amber in its last
// minute, and red pulsing four times a second in its last ten seconds.
func timerStyleAt(u timerUrgency, now time.Time) lipgloss.Style {
	style := lipgloss.NewStyle().Bold(true)
	switch u {
	case timerFinal:
		style = style.Foreground(colorError)
		if now.UnixMilli()/int64(timerFastTick/time.Millisecond)%2 == 1 {
			style = style.Bold(false).Faint(true)
		}
		return style
	case timerSoon:
		return style.Foreground(colorHearing)
	}
	return style.Foreground(colorAccent)
}

// timerStripName is a timer's name as the strip shows it: upper case, capped.
func timerStripName(t events.TimerView) string {
	return timerNameUpTo(t, timerNameRunes)
}

// timerNameUpTo is a timer's upper-case name cut to limit runes.
func timerNameUpTo(t events.TimerView, limit int) string {
	name := []rune(strings.ToUpper(timerEntryName(t)))
	if len(name) > limit {
		name = append(name[:limit-1], '…')
	}
	return string(name)
}

// stopwatchNameUpTo is a stopwatch's upper-case name cut to limit runes.
func stopwatchNameUpTo(w events.StopwatchView, limit int) string {
	name := []rune(strings.ToUpper(stopwatchEntryName(w)))
	if len(name) > limit {
		name = append(name[:limit-1], '…')
	}
	return string(name)
}

// stopwatchSweep is a stopwatch's running bar: one lit cell that steps along
// the timer bar's cells each second, so a stopwatch reads as counting up
// beside timers draining down.
func stopwatchSweep(elapsed time.Duration) (before, lit, after string) {
	at := int(max(elapsed, 0)/time.Second) % timerBarCells
	return strings.Repeat("▱", at), "▰", strings.Repeat("▱", timerBarCells-at-1)
}

// stopwatchClock is a stopwatch's time so far, the way stripClock shows a
// timer's time left.
func stopwatchClock(elapsed time.Duration) string {
	secs := int(max(elapsed, 0) / time.Second)
	switch {
	case secs >= 24*3600:
		return fmt.Sprintf("%dd %02dh", secs/(24*3600), secs%(24*3600)/3600)
	case secs >= 3600:
		return fmt.Sprintf("%d:%02d:%02d", secs/3600, secs%3600/60, secs%60)
	}
	return fmt.Sprintf("%02d:%02d", secs/60, secs%60)
}

// renderStopwatch is one running stopwatch in the strip: name, a sweeping
// cell where a timer's bar is, and the time so far counting up.
func renderStopwatch(w events.StopwatchView, shownName string, now time.Time) string {
	style := lipgloss.NewStyle().Bold(true).Foreground(colorAccent)
	elapsed := now.Sub(w.StartedAt)
	before, lit, after := stopwatchSweep(elapsed)
	return style.Render(shownName) + " " + timerEmptyStyle.Render(before) + style.Render(lit) + timerEmptyStyle.Render(after) + " " + style.Render(stopwatchClock(elapsed))
}

// timerFraction is how much of a timer is left, from 1 down to 0.
func timerFraction(t events.TimerView, now time.Time) float64 {
	if t.Length <= 0 {
		return 0
	}
	return min(max(float64(t.DueAt.Sub(now))/float64(t.Length), 0), 1)
}

// timerBar is a draining bar of timerBarCells cells: ▰ left, ▱ spent.
func timerBar(fraction float64) (full, empty string) {
	n := int(math.Ceil(fraction * timerBarCells))
	return strings.Repeat("▰", n), strings.Repeat("▱", timerBarCells-n)
}

// stripClock is a timer's zero-padded countdown or a reminder's due time.
func stripClock(t events.TimerView, now time.Time) string {
	if t.Length <= 0 {
		return dueClock(t.DueAt, now)
	}
	secs := int(max(t.DueAt.Sub(now), 0).Round(time.Second) / time.Second)
	switch {
	case secs >= 24*3600:
		return fmt.Sprintf("%dd %02dh", secs/(24*3600), secs%(24*3600)/3600)
	case secs >= 3600:
		return fmt.Sprintf("%d:%02d:%02d", secs/3600, secs%3600/60, secs%60)
	}
	return fmt.Sprintf("%02d:%02d", secs/60, secs%60)
}

// renderTimer is one pending timer in the strip: name, draining bar and
// countdown for a timer; name and due time for a reminder.
func renderTimer(t events.TimerView, shownName string, now time.Time) string {
	style := timerStyleAt(timerUrgencyAt(t, now), now)
	name := style.Render(shownName)
	if t.Length <= 0 {
		return name + dimStyle.Render(" @ ") + style.Render(stripClock(t, now))
	}
	full, empty := timerBar(timerFraction(t, now))
	return name + " " + style.Render(full) + timerEmptyStyle.Render(empty) + " " + style.Render(stripClock(t, now))
}

// timerDoneText is a fired timer's line: its name and "▸ DONE", which
// resolve from scrambled glyphs left to right over timerScramble.
func timerDoneText(name string, since time.Duration) string {
	target := []rune(strings.ToUpper(name) + " ▸ DONE")
	if since >= timerScramble {
		return string(target)
	}
	resolved := int(float64(len(target)) * float64(max(since, 0)) / float64(timerScramble))
	frame := int(since / (50 * time.Millisecond))
	out := make([]rune, len(target))
	for i, r := range target {
		if i < resolved || r == ' ' {
			out[i] = r
			continue
		}
		out[i] = timerScrambleGlyphs[(i*7+frame*13)%len(timerScrambleGlyphs)]
	}
	return string(out)
}

// desktop is the strip for the desktop app: each pending timer, and the
// fired timer's resolving "▸ DONE" text while it shows.
func (s timerStrip) desktop(now time.Time) ([]DesktopTimer, string) {
	var out []DesktopTimer
	for _, t := range s.pending {
		fraction := -1.0
		if t.Length > 0 {
			fraction = timerFraction(t, now)
		}
		out = append(out, DesktopTimer{ID: t.ID, Label: t.Label, DueAt: t.DueAt, LengthSeconds: int64(t.Length / time.Second),
			EverySeconds: int64(t.Every / time.Second), Left: t.Left,
			Name: timerStripName(t), Clock: stripClock(t, now), Fraction: fraction, Urgency: timerUrgencyAt(t, now).String()})
	}
	done := ""
	if now.Before(s.doneUntil) {
		done = timerDoneText(s.done, now.Sub(s.doneUntil.Add(-timerDoneShown)))
	}
	return out, done
}

func (u timerUrgency) String() string {
	switch u {
	case timerFinal:
		return "final"
	case timerSoon:
		return "soon"
	}
	return "calm"
}
