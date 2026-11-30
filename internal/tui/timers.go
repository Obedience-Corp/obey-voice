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
// pending ones, soonest first, the one that just fired, and the running
// stopwatches.
type timerStrip struct {
	pending   []events.TimerView
	watches   []events.StopwatchView
	done      string
	doneUntil time.Time
	ticking   bool
}

type timerTickMsg struct{}

type timerCanceller func(ref string) (*timers.Timer, []timers.Timer, error)

type (
	stopwatchStarter func(label string) (timers.Stopwatch, error)
	stopwatchStopper func(ref string) (*timers.Stopwatch, []timers.Stopwatch, error)
)

func (s timerStrip) shown(now time.Time) bool {
	return len(s.pending) > 0 || len(s.watches) > 0 || now.Before(s.doneUntil)
}

func (m *conversationModel) timersChanged(e events.TimersChanged) {
	m.timerStrip.pending = slices.Clone(e.Timers)
	m.timerStrip.watches = slices.Clone(e.Stopwatches)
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
// the timer that just fired, the pending ones soonest first, then the
// running stopwatches. When they outgrow a fifth of the screen the last row
// counts the ones left out.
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
	nameCap := min(max(width-30, timerNameRunes), 2*timerNameRunes)
	type entry struct {
		name   string
		render func(name string) string
	}
	var entries []entry
	for _, t := range m.timerStrip.pending {
		entries = append(entries, entry{timerNameUpTo(t, nameCap), func(name string) string { return renderTimer(t, name, now) }})
	}
	for _, w := range m.timerStrip.watches {
		entries = append(entries, entry{stopwatchNameUpTo(w, nameCap), func(name string) string { return renderStopwatch(w, name, now) }})
	}
	limit := m.height / timerRowsPerHeight
	left := 0
	if len(rows)+len(entries) > limit {
		keep := max(limit-len(rows)-1, 0)
		left = len(entries) - keep
		entries = entries[:keep]
	}
	nameWidth := 0
	for _, e := range entries {
		nameWidth = max(nameWidth, ansi.StringWidth(e.name))
	}
	for _, e := range entries {
		rows = append(rows, e.render(e.name+strings.Repeat(" ", nameWidth-ansi.StringWidth(e.name))))
	}
	if left > 0 {
		more := dimStyle.Render(fmt.Sprintf("+%d more · /timers", left))
		rows = append(rows, more)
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
		for _, notice := range m.timersNotices(time.Now()) {
			m.commandNotice(notice)
		}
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

// timersNotices is what /timers shows: a line of timers and a line of
// stopwatches.
func (m conversationModel) timersNotices(now time.Time) []string {
	if len(m.timerStrip.pending) == 0 && len(m.timerStrip.watches) == 0 {
		return []string{"No timers, reminders or stopwatches."}
	}
	var parts []string
	if len(m.timerStrip.pending) > 0 {
		listed := make([]string, len(m.timerStrip.pending))
		for i, t := range m.timerStrip.pending {
			listed[i] = timerListed(t, now)
		}
		parts = append(parts, "Timers: "+strings.Join(listed, "; ")+" · /timers cancel N")
	}
	if len(m.timerStrip.watches) > 0 {
		listed := make([]string, len(m.timerStrip.watches))
		for i, w := range m.timerStrip.watches {
			listed[i] = stopwatchListed(w, now)
		}
		parts = append(parts, "Stopwatches: "+strings.Join(listed, "; ")+" · /stopwatch stop N")
	}
	return parts
}

func stopwatchListed(w events.StopwatchView, now time.Time) string {
	return fmt.Sprintf("%s. %s, %s so far", w.ID, stopwatchEntryName(w), countdown(now.Sub(w.StartedAt)))
}

func stopwatchEntryName(w events.StopwatchView) string {
	if w.Label != "" {
		return w.Label
	}
	return "stopwatch"
}

// runStopwatchCommand starts a stopwatch, or stops one by its number or
// label, without a model round.
func (m *conversationModel) runStopwatchCommand(args []string) tea.Cmd {
	if m.deps.startStopwatch == nil || m.deps.stopStopwatch == nil {
		m.commandError("Stopwatches are not available in this conversation")
		return nil
	}
	now := time.Now()
	if len(args) > 0 && strings.EqualFold(args[0], "stop") {
		ref := strings.TrimSpace(strings.Join(args[1:], " "))
		stopped, matches, err := m.deps.stopStopwatch(ref)
		switch {
		case err != nil:
			m.commandError("Couldn't stop the stopwatch: " + err.Error())
			return nil
		case stopped != nil:
			m.commandNotice(fmt.Sprintf("Stopped %s at %s", stopwatchEntryName(stopwatchView(*stopped)), countdown(stopped.Elapsed(now))))
		case len(matches) > 1:
			listed := make([]string, len(matches))
			for i, w := range matches {
				listed[i] = stopwatchListed(stopwatchView(w), now)
			}
			m.commandError(fmt.Sprintf("%d stopwatches are running: %s. Stop one by its number.", len(matches), strings.Join(listed, "; ")))
			return nil
		case ref == "":
			m.commandError("No stopwatch is running")
			return nil
		default:
			m.commandError(fmt.Sprintf("No stopwatch matches %q", ref))
			return nil
		}
		return m.resumeListening()
	}
	w, err := m.deps.startStopwatch(strings.TrimSpace(strings.Join(args, " ")))
	if err != nil {
		m.commandError("Couldn't start the stopwatch: " + err.Error())
		return nil
	}
	m.commandNotice(fmt.Sprintf("Started %s. %s · /stopwatch stop %s", w.ID, stopwatchEntryName(stopwatchView(w)), w.ID))
	return m.resumeListening()
}

func stopwatchView(w timers.Stopwatch) events.StopwatchView {
	return events.StopwatchView{ID: w.ID, Label: w.Label, StartedAt: w.StartedAt}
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
