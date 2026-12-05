package pipeline

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/timers"
)

// manualClock fires the scheduler's wake only when the test jumps it.
type manualClock struct {
	mu    sync.Mutex
	now   time.Time
	wakes []*manualWake
}

type manualWake struct {
	clock   *manualClock
	f       func()
	stopped bool
}

func (w *manualWake) Stop() bool {
	w.clock.mu.Lock()
	defer w.clock.mu.Unlock()
	was := !w.stopped
	w.stopped = true
	return was
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) AfterFunc(_ time.Duration, f func()) timers.Stopper {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := &manualWake{clock: c, f: f}
	c.wakes = append(c.wakes, w)
	return w
}

// jump moves the clock and runs the scheduler's current wake.
func (c *manualClock) jump(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var wake *manualWake
	for i := len(c.wakes) - 1; i >= 0; i-- {
		if !c.wakes[i].stopped {
			wake = c.wakes[i]
			break
		}
	}
	if wake != nil {
		wake.stopped = true
	}
	c.mu.Unlock()
	if wake != nil {
		wake.f()
	}
}

type timerHarness struct {
	*personaControlHarness
	clock *manualClock
	mu    sync.Mutex
	fired []events.TimerFired
}

func newTimerHarness(t *testing.T, opts ...harnessOption) *timerHarness {
	t.Helper()
	h := &timerHarness{
		personaControlHarness: newPersonaControlHarness(t, append([]harnessOption{func(c *config.Config) { c.VoiceTimers = true }}, opts...)...),
		clock:                 &manualClock{now: time.Date(2026, 11, 28, 16, 0, 0, 0, time.UTC)},
	}
	sched, err := timers.Open(filepath.Join(t.TempDir(), "timers.json"), h.clock, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sched.Close)
	h.p.Timers = sched
	events.Subscribe(h.p.Events, func(e events.TimerFired) {
		h.mu.Lock()
		h.fired = append(h.fired, e)
		h.mu.Unlock()
	})
	return h
}

func (h *timerHarness) firedEvents() []events.TimerFired {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.fired)
}

func timerToolCall(kv ...string) api.ToolCall {
	return toolCall("timer", kv...)
}

// awaitSpoken waits for line to be synthesized and returns everything spoken.
func (h *timerHarness) awaitSpoken(line string) []string {
	h.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if calls := h.tts.Calls(); slices.Contains(calls, line) {
			return calls
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatalf("%q was never spoken; spoken = %q", line, h.tts.Calls())
	return nil
}

func TestPersonaSetsATimerAndTheHostSaysSo(t *testing.T) {
	for _, voice := range []bool{true, false} {
		h := newTimerHarness(t)
		r := h.turn(voice, "Set a tea timer for ten minutes.", replies(batch(timerToolCall("action", "set", "in", "10m", "label", "tea")), said("Done.")))
		if r.err != nil {
			t.Fatal(r.err)
		}
		if !timerSaid(r, "Timer set for 10 minutes: tea.") {
			t.Fatalf("voice %t: spoken = %q, results %q", voice, r.spoken, timerResults(r))
		}
		if r.chats != 2 || !slices.Contains(r.tools[0], "timer") {
			t.Fatalf("voice %t: requests = %d, tools = %q", voice, r.chats, r.tools)
		}
		list := h.p.Timers.List()
		if len(list) != 1 || list[0].Label != "tea" || !list[0].DueAt.Equal(h.clock.Now().Add(10*time.Minute)) {
			t.Fatalf("voice %t: timers = %+v", voice, list)
		}
		// The call is saved as a tool call and its result, then the model's
		// own reply, which is all the user hears.
		n := len(r.added)
		if n < 3 {
			t.Fatalf("voice %t: saved %+v", voice, r.added)
		}
		call, result, last := r.added[n-3], r.added[n-2], r.added[n-1]
		if call.Role != "assistant" || call.Content != "" || len(call.ToolCalls) != 1 || call.ToolCalls[0].Name != "timer" ||
			call.ToolCalls[0].Arguments != `{"action":"set","in":"10m","label":"tea"}` {
			t.Fatalf("voice %t: saved call = %+v", voice, call)
		}
		if result.Role != "tool" || result.ToolName != "timer" || result.ToolCallID != call.ToolCalls[0].ID || result.Content != "Timer set for 10 minutes: tea. Timer 1 is set, due 4:10 PM." {
			t.Fatalf("voice %t: saved result = %+v", voice, result)
		}
		if last.Role != "assistant" || last.Content != "Done." || last.HostLine {
			t.Fatalf("voice %t: saved reply = %+v", voice, last)
		}
	}
}

func TestTimerListCancelAndRefusals(t *testing.T) {
	h := newTimerHarness(t)
	now := h.clock.Now()
	for _, at := range []time.Duration{4 * time.Minute, 9 * time.Minute} {
		if _, err := h.p.Timers.Set(now.Add(at), "tea", at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.p.Timers.Set(now.Add(time.Hour), "", time.Hour); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		say  string
		call api.ToolCall
		want string
	}{
		{"What timers do I have?", timerToolCall("action", "list"), "3 timers: number 1, tea, 4 minutes left; number 2, tea, 9 minutes left; number 3, 1 hour timer, 1 hour left."},
		{"Cancel the tea timer.", timerToolCall("action", "cancel", "id", "tea"), "Which one? Number 1, tea, 4 minutes left; number 2, tea, 9 minutes left."},
		{"Cancel timer two.", timerToolCall("action", "cancel", "id", "2"), "Cancelled the timer for tea."},
		{"Cancel the bread timer.", timerToolCall("action", "cancel", "id", "bread"), "I have no timer matching bread."},
		{"Remind me whenever.", timerToolCall("action", "set", "at", "whenever"), "I couldn't read whenever as a time, so no reminder was set."},
		{"Remind me at noon today.", timerToolCall("action", "set", "at", "today 9am"), "Today 9am has already passed, so no reminder was set."},
		{"Set a timer.", timerToolCall("action", "set", "label", "tea"), `error: set needs "in", "at" or "every"`},
	} {
		r := h.turn(false, tc.say, replies(batch(tc.call), said("Done.")))
		if r.err != nil || !timerSaid(r, tc.want) {
			t.Fatalf("%s: spoken = %q, err %v; want %q", tc.say, r.spoken, r.err, tc.want)
		}
	}
	if n := len(h.p.Timers.List()); n != 2 {
		t.Fatalf("%d timers left, want 2", n)
	}
}

// A timer that comes due during a turn shows its notice at once, and is
// spoken only after the turn's own reply, once the turn has ended.
func TestTimerFiredDuringATurnSpeaksAfterIt(t *testing.T) {
	for _, voice := range []bool{false, true} {
		t.Run(fmt.Sprintf("voice %t", voice), func(t *testing.T) { timerFiredDuringATurn(t, voice) })
	}
}

func timerFiredDuringATurn(t *testing.T, voice bool) {
	h := newTimerHarness(t)
	h.p.StartTimers()
	if _, err := h.p.Timers.Set(h.clock.Now().Add(time.Minute), "tea", time.Minute); err != nil {
		t.Fatal(err)
	}
	var during sync.Mutex
	var duringFired []events.TimerFired
	var duringSpoken []string
	h.personaControlHarness.mu.Lock()
	h.before = func() {
		h.clock.jump(time.Minute)
		fired := h.firedEvents()
		time.Sleep(20 * time.Millisecond)
		during.Lock()
		duringFired, duringSpoken = fired, h.tts.Calls()
		during.Unlock()
	}
	h.personaControlHarness.mu.Unlock()
	r := h.turn(voice, "How are you?", replies([]api.ChatResponse{{Message: api.Message{Role: "assistant", Content: "Fine, thanks."}, Done: true, DoneReason: "stop"}}))
	if r.err != nil {
		t.Fatal(r.err)
	}
	during.Lock()
	defer during.Unlock()
	if len(duringFired) != 1 || duringFired[0].Label != "tea" || duringFired[0].Message != "Timer: tea." || duringFired[0].Late != 0 {
		t.Fatalf("fired during the turn = %+v, want the tea notice at once", duringFired)
	}
	if slices.Contains(duringSpoken, "Timer: tea.") {
		t.Fatalf("the timer was spoken during the turn: %q", duringSpoken)
	}
	spoken := h.awaitSpoken("Timer: tea.")
	reply, timer := slices.Index(spoken, "Fine, thanks."), slices.Index(spoken, "Timer: tea.")
	if reply < 0 || timer < reply {
		t.Fatalf("spoken = %q, want the reply before the timer", spoken)
	}
	if n := len(h.firedEvents()); n != 1 {
		t.Fatalf("fired %d times, want once", n)
	}
}

// A timer that fell due while the app was closed is shown and said once,
// with the time it was due.
func TestTimerDueWhileClosedIsAnnouncedLate(t *testing.T) {
	h := newTimerHarness(t)
	if _, err := h.p.Timers.Set(h.clock.Now().Add(15*time.Minute), "stretch", 0); err != nil {
		t.Fatal(err)
	}
	h.clock.mu.Lock()
	h.clock.now = h.clock.now.Add(2 * time.Hour)
	h.clock.mu.Unlock()
	h.p.StartTimers()
	got := h.firedEvents()
	if len(got) != 1 || got[0].Message != "Reminder from 4:15 PM: stretch." || got[0].Late != time.Hour+45*time.Minute {
		t.Fatalf("fired = %+v", got)
	}
	h.awaitSpoken("Reminder from 4:15 PM: stretch.")
	h.p.StartTimers()
	if n := len(h.firedEvents()); n != 1 {
		t.Fatalf("fired %d times, want once", n)
	}
}

// With speech muted the notice still shows and nothing is queued to speak.
func TestMutedTimerOnlyShowsTheNotice(t *testing.T) {
	h := newTimerHarness(t)
	h.p.SetOutputMuted(true)
	h.p.StartTimers()
	if _, err := h.p.Timers.Set(h.clock.Now().Add(time.Minute), "", time.Minute); err != nil {
		t.Fatal(err)
	}
	h.clock.jump(time.Minute)
	if got := h.firedEvents(); len(got) != 1 || got[0].Message != "Your 1 minute timer is done." {
		t.Fatalf("fired = %+v", got)
	}
	h.a.mu.Lock()
	pending := len(h.a.pending)
	h.a.mu.Unlock()
	if pending != 0 || len(h.tts.Calls()) != 0 {
		t.Fatalf("muted timer queued %d lines and spoke %q", pending, h.tts.Calls())
	}
}

// The next request shows the model its earlier timer as a tool call and a
// result, with no bracketed note in any reply for it to copy.
func TestNextRequestReadsTheTimerAsAToolCall(t *testing.T) {
	h := newTimerHarness(t)
	h.turn(false, "Set a tea timer for ten minutes.", replies(batch(timerToolCall("action", "set", "in", "10m", "label", "tea")), said("Done.")))
	r := h.turn(false, "Thanks.", replies([]api.ChatResponse{{Message: api.Message{Role: "assistant", Content: "Any time."}, Done: true, DoneReason: "stop"}}))
	if r.err != nil {
		t.Fatal(r.err)
	}
	h.mu.Lock()
	sent := h.lastRequest
	h.mu.Unlock()
	var call, result bool
	for _, m := range sent.Messages {
		if strings.Contains(m.Content, "[Timer") {
			t.Fatalf("the request carries the old note: %q", m.Content)
		}
		call = call || (len(m.ToolCalls) == 1 && m.ToolCalls[0].Function.Name == "timer") || strings.Contains(m.Content, `Tool call: timer({"action":"set","in":"10m","label":"tea"})`)
		result = result || strings.Contains(m.Content, "Timer 1 is set, due 4:10 PM.")
	}
	if !call || !result {
		for _, m := range sent.Messages[1:] {
			t.Logf("%s calls=%d %q", m.Role, len(m.ToolCalls), m.Content)
		}
		t.Fatal("no timer call and result in the request")
	}
}

// A timer line that missed the flush at the end of a turn is pending
// background speech, so an idle host speaks it without waiting for the
// next conversation turn.
func TestMissedTimerLineIsSpokenAtTheNextIdlePoint(t *testing.T) {
	h := newTimerHarness(t)
	h.p.StartTimers()
	if _, err := h.p.Timers.Set(h.clock.Now().Add(time.Minute), "tea", time.Minute); err != nil {
		t.Fatal(err)
	}
	h.p.activeTurns.Add(1)
	h.clock.jump(time.Minute)
	time.Sleep(20 * time.Millisecond)
	h.p.activeTurns.Add(-1)
	if slices.Contains(h.tts.Calls(), "Timer: tea.") {
		t.Fatal("spoken during the turn")
	}
	if !h.p.BackgroundPending() {
		t.Fatal("the waiting timer line is not pending background speech")
	}
	if err := h.p.RunBackgroundTurn(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(h.tts.Calls(), "Timer: tea.") {
		t.Fatalf("spoken = %q", h.tts.Calls())
	}
	if h.p.BackgroundPending() {
		t.Fatal("still pending after it was spoken")
	}
}

// The pending list is sent when timers start and after each set, cancel and
// firing, soonest first, so a display can show it without asking.
func TestTimersChangedFollowsEveryChange(t *testing.T) {
	h := newTimerHarness(t)
	var mu sync.Mutex
	var lists [][]events.TimerView
	events.Subscribe(h.p.Events, func(e events.TimersChanged) {
		mu.Lock()
		lists = append(lists, e.Timers)
		mu.Unlock()
	})
	last := func() []events.TimerView {
		mu.Lock()
		defer mu.Unlock()
		if len(lists) == 0 {
			t.Fatal("no TimersChanged")
		}
		return lists[len(lists)-1]
	}
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(lists)
	}
	h.p.StartTimers()
	if got := last(); len(got) != 0 {
		t.Fatalf("on start = %+v", got)
	}
	// Every turn calls StartTimers; only the first call starts them.
	h.p.StartTimers()
	h.turn(false, "How are you?", replies([]api.ChatResponse{{Message: api.Message{Role: "assistant", Content: "Fine."}, Done: true, DoneReason: "stop"}}))
	if n := count(); n != 1 {
		t.Fatalf("TimersChanged sent %d times with nothing changed", n)
	}
	h.turn(false, "Set a tea timer for ten minutes.", replies(batch(timerToolCall("action", "set", "in", "10m", "label", "tea")), said("Done.")))
	h.turn(false, "Remind me in a minute.", replies(batch(timerToolCall("action", "set", "in", "1m")), said("Done.")))
	if got := last(); len(got) != 2 || got[0].Length != time.Minute || got[1].Label != "tea" {
		t.Fatalf("after two sets = %+v", got)
	}
	h.clock.jump(time.Minute)
	if got := last(); len(got) != 1 || got[0].Label != "tea" {
		t.Fatalf("after one fired = %+v", got)
	}
	before := count()
	if _, _, err := h.p.CancelTimer("bread"); err != nil || count() != before {
		t.Fatalf("a cancel that matched nothing sent a list (err %v)", err)
	}
	if cancelled, _, err := h.p.CancelTimer("tea"); err != nil || cancelled == nil {
		t.Fatalf("cancel tea: %+v, %v", cancelled, err)
	}
	if got := last(); len(got) != 0 {
		t.Fatalf("after cancelling = %+v", got)
	}
}

// When the persona that set the timer answers again, its request carries the
// timer as its own tool call and result, the form it uses for every tool.
func TestPersonaReadsItsOwnTimerAsAToolCall(t *testing.T) {
	h := newTimerHarness(t)
	n := 0
	h.p.AdmitInput = func(_ context.Context, input string, _ bool) (ResponseAdmission, error) {
		n++
		return ResponseAdmission{Request: input, Envelope: events.ResponseEnvelope{
			ResponseID: fmt.Sprintf("response-%d", n), PersonaID: "robin", DisplayName: "Robin"}}, nil
	}
	h.turn(false, "Set a tea timer for ten minutes.", replies(batch(timerToolCall("action", "set", "in", "10m", "label", "tea")), said("Done.")))
	if r := h.turn(false, "Thanks.", replies([]api.ChatResponse{{Message: api.Message{Role: "assistant", Content: "Any time."}, Done: true, DoneReason: "stop"}})); r.err != nil {
		t.Fatal(r.err)
	}
	h.mu.Lock()
	sent := h.lastRequest
	h.mu.Unlock()
	call := -1
	for i, m := range sent.Messages {
		if strings.Contains(m.Content, "[Timer") {
			t.Fatalf("the request carries the old note: %q", m.Content)
		}
		if m.Role == "assistant" && len(m.ToolCalls) == 1 && m.ToolCalls[0].Function.Name == "timer" {
			call = i
		}
	}
	if call < 0 || call+2 >= len(sent.Messages) || sent.Messages[call+1].Role != "tool" ||
		!strings.Contains(sent.Messages[call+1].Content, "Timer 1 is set") ||
		sent.Messages[call+2].Role != "assistant" || sent.Messages[call+2].Content != "Done." {
		for _, m := range sent.Messages[1:] {
			t.Logf("%s calls=%d %q", m.Role, len(m.ToolCalls), m.Content)
		}
		t.Fatal("the persona's own timer is not a tool call, its result and its reply")
	}
}

func TestPersonaEditsATimerAndTheHostSaysWhatChanged(t *testing.T) {
	h := newTimerHarness(t)
	h.p.StartTimers()
	now := h.clock.Now()
	if _, err := h.p.Timers.Set(now.Add(10*time.Minute), "tea", 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := h.p.Timers.Set(now.Add(time.Hour), "", time.Hour); err != nil {
		t.Fatal(err)
	}

	r := h.turn(false, "Make the tea timer twenty minutes.", replies(batch(timerToolCall("action", "edit", "id", "tea", "in", "20m")), said("Done.")))
	if r.err != nil || !timerSaid(r, "Reset the timer for tea to 20 minutes.") {
		t.Fatalf("spoken = %q, err %v", r.spoken, r.err)
	}
	if n := len(r.added); n < 2 || r.added[n-2].Role != "tool" || r.added[n-2].Content != "Reset the timer for tea to 20 minutes. Timer 1 is now due 4:20 PM." {
		t.Fatalf("saved %+v", r.added)
	}
	h.clock.jump(10 * time.Minute)
	if got := h.firedEvents(); len(got) != 0 {
		t.Fatalf("fired at the old time: %+v", got)
	}
	h.clock.jump(10 * time.Minute)
	if got := h.firedEvents(); len(got) != 1 || got[0].ID != "1" || !got[0].DueAt.Equal(now.Add(20*time.Minute)) {
		t.Fatalf("fired = %+v, want timer 1 once at its new time", got)
	}
	h.awaitSpoken("Timer: tea.")

	for _, tc := range []struct {
		say  string
		call api.ToolCall
		want string
	}{
		{"Move timer two to five and call it laundry.", timerToolCall("action", "edit", "id", "2", "at", "5pm", "label", "laundry"), "Moved the 1 hour timer to 5:00 PM and renamed it to laundry."},
		{"At that point, fold it for me.", timerToolCall("action", "edit", "id", "laundry", "prompt", "fold the laundry"), "Gave the reminder for laundry a new prompt: fold the laundry."},
		{"Move the bread timer.", timerToolCall("action", "edit", "id", "bread", "in", "5m"), "I have no timer matching bread."},
		{"Change timer two.", timerToolCall("action", "edit", "id", "2"), editNothingLine},
		{"Move it to nine this morning.", timerToolCall("action", "edit", "id", "2", "at", "today 9am"), "Today 9am has already passed, so no timer was changed."},
		{"Move it.", timerToolCall("action", "edit", "id", "2", "in", "5m", "at", "5pm"), `error: edit takes "in" or "at", not both`},
	} {
		r := h.turn(false, tc.say, replies(batch(tc.call), said("Done.")))
		if r.err != nil || !timerSaid(r, tc.want) {
			t.Fatalf("%s: spoken = %q, err %v; want %q", tc.say, r.spoken, r.err, tc.want)
		}
	}
	list := h.p.Timers.List()
	if len(list) != 1 || list[0].ID != "2" || list[0].Label != "laundry" || list[0].Prompt != "fold the laundry" || list[0].Length != 0 ||
		!list[0].DueAt.Equal(time.Date(2026, 11, 28, 17, 0, 0, 0, time.UTC)) {
		t.Fatalf("timers = %+v", list)
	}
}

// said is a model round that answers in words.
func said(text string) []api.ChatResponse {
	return []api.ChatResponse{{Message: api.Message{Role: "assistant", Content: text}, Done: true, DoneReason: "stop"}}
}

// timerResults is what the turn's timer calls returned to the model.
func timerResults(r controlTurnResult) []string {
	var out []string
	for _, turn := range r.added {
		if turn.Role == "tool" && turn.ToolName == "timer" {
			out = append(out, turn.Content)
		}
	}
	return out
}

// timerSaid reports whether the turn's first timer call returned want, as
// the line a person would have heard, and the user heard only the model's
// own reply.
func timerSaid(r controlTurnResult, want string) bool {
	results := timerResults(r)
	return len(results) > 0 && strings.HasPrefix(results[0], want) && slices.Equal(r.spoken, []string{"Done."})
}
