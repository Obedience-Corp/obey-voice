package tui

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/timers"
)

var stripNow = time.Date(2026, 11, 29, 16, 0, 0, 0, time.UTC)

func stripTimers() []events.TimerView {
	return []events.TimerView{
		{ID: "1", Label: "tea", DueAt: stripNow.Add(4*time.Minute + 32*time.Second), Length: 10 * time.Minute},
		{ID: "2", DueAt: stripNow.Add(45 * time.Second), Length: time.Minute},
		{ID: "3", Label: "call the vet", DueAt: stripNow.Add(time.Hour)},
	}
}

func TestTimerStripLook(t *testing.T) {
	tea, short, vet := stripTimers()[0], stripTimers()[1], stripTimers()[2]
	if got := stripClock(tea, stripNow); got != "04:32" {
		t.Errorf("tea clock = %q", got)
	}
	if got := stripClock(events.TimerView{DueAt: stripNow.Add(time.Hour + 4*time.Minute + 32*time.Second), Length: 2 * time.Hour}, stripNow); got != "1:04:32" {
		t.Errorf("hour clock = %q", got)
	}
	if got := stripClock(vet, stripNow); got != "5:00 PM" {
		t.Errorf("reminder clock = %q", got)
	}
	if full, empty := timerBar(timerFraction(tea, stripNow)); full != "▰▰▰▰▰" || empty != "▱▱▱▱▱" {
		t.Errorf("tea bar = %q%q", full, empty)
	}
	if full, empty := timerBar(0); full != "" || empty != "▱▱▱▱▱▱▱▱▱▱" {
		t.Errorf("spent bar = %q%q", full, empty)
	}
	for _, tc := range []struct {
		left time.Duration
		want timerUrgency
	}{{2 * time.Minute, timerCalm}, {time.Minute, timerSoon}, {11 * time.Second, timerSoon}, {10 * time.Second, timerFinal}, {0, timerFinal}} {
		if got := timerUrgencyAt(events.TimerView{DueAt: stripNow.Add(tc.left)}, stripNow); got != tc.want {
			t.Errorf("%v left: urgency %v, want %v", tc.left, got, tc.want)
		}
	}
	if got := timerStripName(short); got != "TIMER" {
		t.Errorf("unlabelled name = %q", got)
	}
	if got := timerStripName(events.TimerView{Label: "pick the kids up from school"}); got != "PICK THE KIDS U…" {
		t.Errorf("long name = %q", got)
	}
}

// A fired timer's name starts scrambled and resolves to "NAME ▸ DONE".
func TestFiredTimerNameResolves(t *testing.T) {
	want := "TEA ▸ DONE"
	start := timerDoneText("tea", 0)
	if start == want || len([]rune(start)) != len([]rune(want)) || !strings.Contains(start, " ") {
		t.Fatalf("start = %q", start)
	}
	if mid := timerDoneText("tea", timerScramble/2); !strings.HasPrefix(mid, "TEA") || mid == want {
		t.Fatalf("halfway = %q", mid)
	}
	if got := timerDoneText("tea", timerScramble); got != want {
		t.Fatalf("resolved = %q", got)
	}
}

// Timers stack under the work strip, one to a row with their bars lined up,
// and each row fits the width.
func TestTimersStackOneToARow(t *testing.T) {
	m := sizedConversation(t, 100, 30)
	if rows := m.workStripRows(stripNow); rows != 0 {
		t.Fatalf("rows with no timers = %d", rows)
	}
	m.handleEvent(events.TimersChanged{Timers: stripTimers()})
	if rows := m.workStripRows(stripNow); rows != 3 {
		t.Fatalf("rows with three timers = %d", rows)
	}
	lines := m.timerLines(stripNow)
	want := []string{
		"TIMERS ▸ TEA          ▰▰▰▰▰▱▱▱▱▱ 04:32",
		"       ▸ TIMER        ▰▰▰▰▰▰▰▰▱▱ 00:45",
		"       ▸ CALL THE VET @ 5:00 PM",
	}
	for i, w := range want {
		if got := stripANSI(lines[i]); got != w {
			t.Fatalf("row %d = %q, want %q", i, got, w)
		}
	}
	view := stripANSI(m.View())
	for _, w := range []string{"TIMERS ▸ TEA          ", "       ▸ TIMER        ", "       ▸ CALL THE VET @ "} {
		if !strings.Contains(view, w) {
			t.Fatalf("the view lacks %q", w)
		}
	}

	narrow := sizedConversation(t, 30, 30)
	narrow.handleEvent(events.TimersChanged{Timers: stripTimers()})
	for _, line := range narrow.timerLines(stripNow) {
		if lipgloss.Width(line) > 30 {
			t.Fatalf("narrow row %q is %d wide", stripANSI(line), lipgloss.Width(line))
		}
	}

	m.handleEvent(events.TimersChanged{})
	if rows := m.workStripRows(time.Now()); rows != 0 {
		t.Fatalf("rows after the last timer went = %d", rows)
	}
}

// A long name shows whole on its own row, up to twice the desktop's cap.
func TestStackedTimerKeepsItsLongName(t *testing.T) {
	m := sizedConversation(t, 100, 30)
	m.handleEvent(events.TimersChanged{Timers: []events.TimerView{
		{ID: "1", Label: "five minute timer", DueAt: stripNow.Add(4 * time.Minute), Length: 5 * time.Minute},
		{ID: "2", Label: "pick the kids up from school and then the dry cleaning", DueAt: stripNow.Add(time.Hour)},
	}})
	lines := m.timerLines(stripNow)
	if got := stripANSI(lines[0]); !strings.Contains(got, "FIVE MINUTE TIMER ") {
		t.Fatalf("first row = %q", got)
	}
	if got := stripANSI(lines[1]); !strings.Contains(got, "PICK THE KIDS UP FROM SCHOOL AN…") {
		t.Fatalf("second row = %q", got)
	}
}

// Timers that outgrow a fifth of the screen leave a row counting the rest;
// the shortest screen that shows timers keeps two rows.
func TestTooManyTimersCountTheRest(t *testing.T) {
	var many []events.TimerView
	for i := range 9 {
		many = append(many, events.TimerView{ID: strconv.Itoa(i + 1), DueAt: stripNow.Add(time.Duration(i+1) * time.Minute), Length: 10 * time.Minute})
	}
	m := sizedConversation(t, 100, 30)
	m.handleEvent(events.TimersChanged{Timers: many})
	lines := m.timerLines(stripNow)
	if len(lines) != 6 {
		t.Fatalf("rows = %d, want 6 on a 30-row screen", len(lines))
	}
	if got := stripANSI(lines[5]); got != "       ▸ +4 more · /timers" {
		t.Fatalf("last row = %q", got)
	}

	m.handleEvent(events.TimerFired{ID: "0", Label: "tea"})
	lines = m.timerLines(time.Now())
	if len(lines) != 6 || !strings.Contains(stripANSI(lines[5]), "+5 more") {
		t.Fatalf("with a fired timer: %d rows, last %q", len(lines), stripANSI(lines[len(lines)-1]))
	}

	short := sizedConversation(t, 100, 12)
	short.handleEvent(events.TimersChanged{Timers: many})
	lines = short.timerLines(stripNow)
	if len(lines) != 2 || !strings.Contains(stripANSI(lines[1]), "+8 more") {
		t.Fatalf("short screen rows %q", stripANSI(strings.Join(lines, " / ")))
	}
}

// A fired timer stays in the row while its name resolves and for a few
// seconds after, then the row goes.
func TestFiredTimerShowsThenLeaves(t *testing.T) {
	m := sizedConversation(t, 100, 30)
	m.handleEvent(events.TimerFired{ID: "1", Label: "tea", Message: "Timer: tea."})
	now := time.Now()
	if m.workStripRows(now) != 1 || !m.timerStrip.fast(now) {
		t.Fatalf("rows %d, fast %t right after firing", m.workStripRows(now), m.timerStrip.fast(now))
	}
	if later := now.Add(timerScramble + 100*time.Millisecond); m.timerStrip.fast(later) || !strings.Contains(stripANSI(strings.Join(m.timerLines(later), "\n")), "TEA ▸ DONE") {
		t.Fatalf("after the scramble: %q", stripANSI(strings.Join(m.timerLines(later), "\n")))
	}
	if gone := now.Add(timerDoneShown + time.Second); m.workStripRows(gone) != 0 {
		t.Fatal("the fired timer never left the row")
	}
}

func TestTimerTickRunsOnlyWhileTheRowShows(t *testing.T) {
	m := sizedConversation(t, 100, 30)
	if m.ensureTimerTick() != nil {
		t.Fatal("ticking with no timers")
	}
	m.handleEvent(events.TimersChanged{Timers: stripTimers()})
	if m.ensureTimerTick() == nil {
		t.Fatal("no tick with timers pending")
	}
	if m.ensureTimerTick() != nil {
		t.Fatal("a second tick was scheduled while one is pending")
	}
	if !m.timerStrip.fast(stripTimers()[1].DueAt.Add(-5 * time.Second)) {
		t.Fatal("not fast in a timer's last seconds")
	}
}

func TestTimersCommandListsAndCancels(t *testing.T) {
	m := sizedConversation(t, 100, 30)
	m.handleEvent(events.TimersChanged{Timers: stripTimers()})
	var asked []string
	m.deps.cancelTimer = func(ref string) (*timers.Timer, []timers.Timer, error) {
		asked = append(asked, ref)
		switch ref {
		case "1":
			return &timers.Timer{ID: "1", Label: "tea", DueAt: time.Now().Add(time.Minute), Length: 10 * time.Minute}, nil, nil
		case "t":
			return nil, []timers.Timer{{ID: "1", Label: "tea", Length: time.Minute}, {ID: "2", Label: "toast", Length: time.Minute}}, nil
		case "broken":
			return nil, nil, errors.New("disk full")
		}
		return nil, nil, nil
	}
	if got := strings.Join(m.timersNotices(stripNow), "\n"); !strings.Contains(got, "1. tea, 4:32 left") || !strings.Contains(got, "3. call the vet, at 5:00 PM") {
		t.Fatalf("notice = %q", got)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"cancel", "1"}, "Cancelled 1. tea"},
		{[]string{"cancel", "t"}, `"t" matches 2 timers`},
		{[]string{"cancel", "bread"}, `No timer matches "bread"`},
		{[]string{"cancel", "broken"}, "disk full"},
		{[]string{"cancel"}, "usage: /timers"},
		{[]string{"stop", "1"}, "usage: /timers"},
	} {
		m.runTimersCommand(tc.args)
		if got := stripANSI(m.View()); !strings.Contains(got, tc.want) {
			t.Fatalf("/timers %v: view lacks %q", tc.args, tc.want)
		}
	}
	if strings.Join(asked, ",") != "1,t,bread,broken" {
		t.Fatalf("cancel asked for %q", asked)
	}
	m.deps.cancelTimer = nil
	m.runTimersCommand([]string{"cancel", "1"})
	if !strings.Contains(stripANSI(m.View()), "Timers are not available") {
		t.Fatal("no message without timers")
	}
}

func TestDesktopStripCarriesTheTimers(t *testing.T) {
	s := timerStrip{pending: stripTimers(), done: "bread", doneUntil: stripNow.Add(timerDoneShown)}
	got, done := s.desktop(stripNow)
	if len(got) != 3 || got[0].Name != "TEA" || got[0].Clock != "04:32" || got[0].Urgency != "calm" || got[1].Urgency != "soon" {
		t.Fatalf("timers = %+v", got)
	}
	if got[2].Fraction != -1 || got[2].Clock != "5:00 PM" || got[0].Fraction <= 0.4 || got[0].Fraction >= 0.5 {
		t.Fatalf("fractions = %v, %v", got[0].Fraction, got[2].Fraction)
	}
	if done == "" || done == "BREAD ▸ DONE" {
		t.Fatalf("done right after firing = %q, want it scrambled", done)
	}
	if got[0].EverySeconds != 0 || got[0].Left != 0 {
		t.Fatalf("a timer that goes off once repeats: %+v", got[0])
	}
	stretch := timerStrip{pending: []events.TimerView{{ID: "4", Label: "stretch", DueAt: stripNow.Add(time.Hour), Length: time.Hour, Every: time.Hour, Left: 3}}}
	if got, _ := stretch.desktop(stripNow); got[0].EverySeconds != 3600 || got[0].Left != 3 {
		t.Fatalf("repeating timer = %+v", got[0])
	}
	if _, done := s.desktop(stripNow.Add(timerScramble)); done != "BREAD ▸ DONE" {
		t.Fatalf("resolved done = %q", done)
	}
	if _, done := s.desktop(stripNow.Add(timerDoneShown)); done != "" {
		t.Fatalf("done after it left = %q", done)
	}
}

// The terminal bell rings only for a timer nothing will say.
func TestUnspokenTimerRingsTheTerminalBell(t *testing.T) {
	for _, tc := range []struct {
		sound events.TimerSound
		want  string
	}{{events.TimerBell, "\a"}, {events.TimerChime, ""}, {events.TimerSilent, ""}} {
		m := sizedConversation(t, 100, 30)
		var bell strings.Builder
		m.bell = &bell
		m.handleEvent(events.TimerFired{ID: "1", Label: "tea", Message: "Timer: tea.", Sound: tc.sound})
		if bell.String() != tc.want {
			t.Fatalf("sound %q rang %q, want %q", tc.sound, bell.String(), tc.want)
		}
	}
}

// A timer's prompt shows in the chat under the timer's label, not as the
// person's own words.
func TestScheduledPromptShowsAsTheTimers(t *testing.T) {
	m := sizedConversation(t, 100, 30)
	m.handleEvent(events.UserInput{Text: "draw a cat", Scheduled: "Scheduled · due 4:01 PM"})
	last := stripANSI(m.items[len(m.items)-1].sys)
	if !strings.Contains(last, "⏰ Scheduled · due 4:01 PM") || !strings.Contains(last, "draw a cat") {
		t.Fatalf("chat line = %q", last)
	}
}

// A running stopwatch has its own row after the timers, counting up, and
// keeps the strip and its tick alive with no timer set.
func TestStopwatchRowCountsUp(t *testing.T) {
	m := sizedConversation(t, 100, 30)
	run := events.StopwatchView{ID: "4", Label: "run", StartedAt: stripNow.Add(-(12*time.Minute + 3*time.Second))}
	m.handleEvent(events.TimersChanged{Stopwatches: []events.StopwatchView{run}})
	if m.ensureTimerTick() == nil {
		t.Fatal("no tick with only a stopwatch running")
	}
	lines := m.timerLines(stripNow)
	if len(lines) != 1 || stripANSI(lines[0]) != "TIMERS ▸ RUN ▱▱▱▰▱▱▱▱▱▱ 12:03" {
		t.Fatalf("stopwatch row = %q", stripANSI(strings.Join(lines, " / ")))
	}
	if got := stripANSI(m.timerLines(stripNow.Add(time.Second))[0]); got != "TIMERS ▸ RUN ▱▱▱▱▰▱▱▱▱▱ 12:04" {
		t.Fatalf("a second later = %q", got)
	}

	m.handleEvent(events.TimersChanged{Timers: stripTimers(), Stopwatches: []events.StopwatchView{run, {ID: "5", StartedAt: stripNow.Add(-2 * time.Hour)}}})
	lines = m.timerLines(stripNow)
	want := []string{
		"TIMERS ▸ TEA          ▰▰▰▰▰▱▱▱▱▱ 04:32",
		"       ▸ TIMER        ▰▰▰▰▰▰▰▰▱▱ 00:45",
		"       ▸ CALL THE VET @ 5:00 PM",
		"       ▸ RUN          ▱▱▱▰▱▱▱▱▱▱ 12:03",
		"       ▸ STOPWATCH    ▰▱▱▱▱▱▱▱▱▱ 2:00:00",
	}
	if len(lines) != len(want) {
		t.Fatalf("rows = %q", stripANSI(strings.Join(lines, " / ")))
	}
	for i, w := range want {
		if got := stripANSI(lines[i]); got != w {
			t.Fatalf("row %d = %q, want %q", i, got, w)
		}
	}
	if got := strings.Join(m.timersNotices(stripNow), "\n"); !strings.Contains(got, "1. tea, 4:32 left") || !strings.Contains(got, "Stopwatches: 4. run, 12:03 so far; 5. stopwatch, 2:00:00 so far · /stopwatch stop N") {
		t.Fatalf("notice = %q", got)
	}

	short := sizedConversation(t, 100, 15)
	short.handleEvent(events.TimersChanged{Timers: stripTimers(), Stopwatches: []events.StopwatchView{run}})
	if lines := short.timerLines(stripNow); len(lines) != 3 || !strings.Contains(stripANSI(lines[2]), "+2 more") {
		t.Fatalf("a stopwatch is not counted when the rows run out: %q", stripANSI(strings.Join(lines, " / ")))
	}
}

func TestStopwatchCommandStartsAndStops(t *testing.T) {
	m := sizedConversation(t, 100, 30)
	var started []string
	var stopRefs []string
	m.deps.startStopwatch = func(label string) (timers.Stopwatch, error) {
		started = append(started, label)
		if label == "broken" {
			return timers.Stopwatch{}, errors.New("disk full")
		}
		return timers.Stopwatch{ID: "4", Label: label, StartedAt: time.Now()}, nil
	}
	m.deps.stopStopwatch = func(ref string) (*timers.Stopwatch, []timers.Stopwatch, error) {
		stopRefs = append(stopRefs, ref)
		switch ref {
		case "4":
			return &timers.Stopwatch{ID: "4", Label: "run", StartedAt: time.Now().Add(-(3*time.Minute + 2*time.Second))}, nil, nil
		case "":
			return nil, []timers.Stopwatch{{ID: "4", Label: "run"}, {ID: "5"}}, nil
		}
		return nil, nil, nil
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"the", "run"}, "Started 4. the run · /stopwatch stop 4"},
		{nil, "Started 4. stopwatch"},
		{[]string{"broken"}, "disk full"},
		{[]string{"stop", "4"}, "Stopped run at 3:02"},
		{[]string{"stop"}, "2 stopwatches are running"},
		{[]string{"stop", "walk"}, `No stopwatch matches "walk"`},
	} {
		m.runStopwatchCommand(tc.args)
		if got := stripANSI(m.View()); !strings.Contains(got, tc.want) {
			t.Fatalf("/stopwatch %v: view lacks %q", tc.args, tc.want)
		}
	}
	if strings.Join(started, ",") != "the run,,broken" || strings.Join(stopRefs, ",") != "4,,walk" {
		t.Fatalf("started %q, stopped %q", started, stopRefs)
	}
	m.deps.startStopwatch, m.deps.stopStopwatch = nil, nil
	m.runStopwatchCommand(nil)
	if !strings.Contains(stripANSI(m.View()), "Stopwatches are not available") {
		t.Fatal("no message without timers")
	}
}
