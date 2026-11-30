package tui

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/timers"
)

// timerDoneShown is how long a timer that just fired stays in the strip.
const timerDoneShown = 5 * time.Second

// timerStrip is what the conversation shows of the user's timers: the
// pending ones, soonest first, and the one that just fired.
type timerStrip struct {
	pending   []events.TimerView
	done      string
	doneUntil time.Time
	ticking   bool
}

type timerTickMsg struct{}

type timerCanceller func(ref string) (*timers.Timer, []timers.Timer, error)

func (s timerStrip) shown(now time.Time) bool {
	return len(s.pending) > 0 || now.Before(s.doneUntil)
}

func (m *conversationModel) timersChanged(e events.TimersChanged) {
	m.timerStrip.pending = slices.Clone(e.Timers)
	m.reflowTimers(time.Now())
}

func (m *conversationModel) timerFired(e events.TimerFired) {
	if e.Sound == events.TimerBell && m.bell != nil {
		_, _ = io.WriteString(m.bell, "\a")
	}
	now := time.Now()
	m.timerStrip.done = e.Label
	if m.timerStrip.done == "" {
		m.timerStrip.done = "Timer"
	}
	m.timerStrip.doneUntil = now.Add(timerDoneShown)
	m.reflowTimers(now)
}

// reflowTimers lays the conversation out again when the strip gains or loses
// its timer row, and otherwise only moves the strip's clock.
func (m *conversationModel) reflowTimers(now time.Time) {
	if m.workStripRows(now) != m.workStripReservedRows {
		m.reflowAt(now)
		return
	}
	m.workStripRenderAt = now
}

// timerFastTick redraws the strip while a timer is in its last seconds or
// one that just fired is resolving; otherwise it redraws each second.
const timerFastTick = 250 * time.Millisecond

// ensureTimerTick redraws the countdown while the row shows.
func (m *conversationModel) ensureTimerTick() tea.Cmd {
	now := time.Now()
	if m.timerStrip.ticking || !m.timerStrip.shown(now) {
		return nil
	}
	m.timerStrip.ticking = true
	if m.timerStrip.fast(now) {
		return tea.Tick(timerFastTick, func(time.Time) tea.Msg { return timerTickMsg{} })
	}
	return tea.Every(time.Second, func(time.Time) tea.Msg { return timerTickMsg{} })
}

func (m *conversationModel) onTimerTick() tea.Cmd {
	m.timerStrip.ticking = false
	m.reflowTimers(time.Now())
	return m.ensureTimerTick()
}

// fast reports a timer in its last seconds, or a fired name still resolving.
func (s timerStrip) fast(now time.Time) bool {
	if now.Before(s.doneUntil) && now.Sub(s.doneUntil.Add(-timerDoneShown)) < timerScramble {
		return true
	}
	for _, t := range s.pending {
		if timerUrgencyAt(t, now) == timerFinal {
			return true
		}
	}
	return false
}

func (m conversationModel) timerRows(now time.Time) int {
	if !m.timerStrip.shown(now) || m.height < 10 {
		return 0
	}
	return 1
}

// timerLine is the strip's timer row, cut to the width with a count of the
// timers left out.
func (m conversationModel) timerLine(now time.Time) string {
	if m.timerRows(now) == 0 {
		return ""
	}
	var parts []string
	if now.Before(m.timerStrip.doneUntil) {
		fired := m.timerStrip.doneUntil.Add(-timerDoneShown)
		parts = append(parts, timerDoneStyle.Render(timerDoneText(m.timerStrip.done, now.Sub(fired))))
	}
	for _, t := range m.timerStrip.pending {
		parts = append(parts, renderTimer(t, now))
	}
	width := max(m.width, 1)
	sep := dimStyle.Render("  │  ")
	line := timerLabelStyle.Render("TIMERS") + dimStyle.Render(" ▸ ") + parts[0]
	for i := 1; i < len(parts); i++ {
		next := line + sep + parts[i]
		more := ""
		if left := len(parts) - i - 1; left > 0 {
			more = fmt.Sprintf("  │  +%d more", left)
		}
		if ansi.StringWidth(next)+ansi.StringWidth(more) > width {
			line += sep + dimStyle.Render(fmt.Sprintf("+%d more", len(parts)-i))
			break
		}
		line = next
	}
	return ansi.Truncate(line, width, "…")
}

// countdown is time left as 4:32, 1:04:32, or 2d 3h past a day.
func countdown(d time.Duration) string {
	secs := int(max(d, 0).Round(time.Second) / time.Second)
	switch {
	case secs >= 24*3600:
		return fmt.Sprintf("%dd %dh", secs/(24*3600), secs%(24*3600)/3600)
	case secs >= 3600:
		return fmt.Sprintf("%d:%02d:%02d", secs/3600, secs%3600/60, secs%60)
	}
	return fmt.Sprintf("%d:%02d", secs/60, secs%60)
}

// dueClock is a reminder's time, with its day when it is not today.
func dueClock(due, now time.Time) string {
	due = due.In(now.Location())
	clock := due.Format("3:04 PM")
	y, m, d := due.Date()
	ny, nm, nd := now.Date()
	switch {
	case y == ny && m == nm && d == nd:
		return clock
	case due.Sub(now) < 6*24*time.Hour:
		return due.Format("Mon ") + clock
	}
	return due.Format("Jan 2 ") + clock
}

// runTimersCommand shows the pending timers, or cancels one by its number
// or label without a model round.
func (m *conversationModel) runTimersCommand(args []string) tea.Cmd {
	if len(args) == 0 {
		m.commandNotice(m.timersNotice(time.Now()))
		return m.resumeListening()
	}
	if !strings.EqualFold(args[0], "cancel") {
		m.commandError("usage: /timers [cancel N|label]")
		return nil
	}
	if m.deps.cancelTimer == nil {
		m.commandError("Timers are not available in this conversation")
		return nil
	}
	ref := strings.TrimSpace(strings.Join(args[1:], " "))
	if ref == "" {
		m.commandError("usage: /timers [cancel N|label]")
		return nil
	}
	cancelled, matches, err := m.deps.cancelTimer(ref)
	switch {
	case err != nil:
		m.commandError("Couldn't cancel the timer: " + err.Error())
		return nil
	case cancelled != nil:
		m.commandNotice("Cancelled " + timerListed(timerView(*cancelled), time.Now()))
	case len(matches) > 1:
		listed := make([]string, len(matches))
		for i, t := range matches {
			listed[i] = timerListed(timerView(t), time.Now())
		}
		m.commandError(fmt.Sprintf("%q matches %d timers: %s. Cancel one by its number.", ref, len(matches), strings.Join(listed, "; ")))
		return nil
	default:
		m.commandError(fmt.Sprintf("No timer matches %q", ref))
		return nil
	}
	return m.resumeListening()
}

func (m conversationModel) timersNotice(now time.Time) string {
	if len(m.timerStrip.pending) == 0 {
		return "No timers or reminders."
	}
	listed := make([]string, len(m.timerStrip.pending))
	for i, t := range m.timerStrip.pending {
		listed[i] = timerListed(t, now)
	}
	return "Timers: " + strings.Join(listed, "; ") + " · /timers cancel N"
}

func timerListed(t events.TimerView, now time.Time) string {
	if t.Length > 0 {
		return fmt.Sprintf("%s. %s, %s left", t.ID, timerEntryName(t), countdown(t.DueAt.Sub(now)))
	}
	return fmt.Sprintf("%s. %s, at %s", t.ID, timerEntryName(t), dueClock(t.DueAt, now))
}

func timerEntryName(t events.TimerView) string {
	switch {
	case t.Label != "":
		return t.Label
	case t.Length > 0:
		return "timer"
	}
	return "reminder"
}

func timerView(t timers.Timer) events.TimerView {
	return events.TimerView{ID: t.ID, Label: t.Label, DueAt: t.DueAt, Length: t.Length}
}
