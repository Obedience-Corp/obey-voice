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
// a timer row, and otherwise only moves the strip's clock.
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

// timerRowsPerHeight is how many terminal rows share one timer row: the
// stacked timers take at most a fifth of the screen.
const timerRowsPerHeight = 5

func (m conversationModel) timerRows(now time.Time) int {
	return len(m.timerLines(now))
}

// timerLines is the strip's timers, one to a row with their bars lined up:
// the timer that just fired, then the pending ones soonest first. When they
// outgrow a fifth of the screen the last row counts the ones left out.
func (m conversationModel) timerLines(now time.Time) []string {
	if !m.timerStrip.shown(now) || m.height < 10 {
		return nil
	}
	width := max(m.width, 1)
	var rows []string
	if now.Before(m.timerStrip.doneUntil) {
		fired := m.timerStrip.doneUntil.Add(-timerDoneShown)
		rows = append(rows, timerDoneStyle.Render(timerDoneText(m.timerStrip.done, now.Sub(fired))))
	}
	pending := m.timerStrip.pending
	limit := max(m.height/timerRowsPerHeight, 1)
	left := 0
	if len(rows)+len(pending) > limit {
		keep := max(limit-len(rows)-1, 0)
		if limit == 1 && len(rows) == 0 {
			keep = 1
		}
		left = len(pending) - keep
		pending = pending[:keep]
	}
	nameCap := min(max(width-30, timerNameRunes), 2*timerNameRunes)
	names := make([]string, len(pending))
	nameWidth := 0
	for i, t := range pending {
		names[i] = timerNameUpTo(t, nameCap)
		nameWidth = max(nameWidth, ansi.StringWidth(names[i]))
	}
	for i, t := range pending {
		pad := strings.Repeat(" ", nameWidth-ansi.StringWidth(names[i]))
		rows = append(rows, renderTimer(t, names[i]+pad, now))
	}
	if left > 0 {
		more := dimStyle.Render(fmt.Sprintf("+%d more · /timers", left))
		if len(rows) < limit {
			rows = append(rows, more)
		} else {
			rows[len(rows)-1] += dimStyle.Render("  │  ") + more
		}
	}
	label := timerLabelStyle.Render("TIMERS") + dimStyle.Render(" ▸ ")
	indent := strings.Repeat(" ", ansi.StringWidth("TIMERS")) + dimStyle.Render(" ▸ ")
	for i := range rows {
		lead := indent
		if i == 0 {
			lead = label
		}
		rows[i] = ansi.Truncate(lead+rows[i], width, "…")
	}
	return rows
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
