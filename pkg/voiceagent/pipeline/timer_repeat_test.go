package pipeline

import (
	"slices"
	"testing"
	"time"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/timers"
)

// timerArgsCall is a timer call whose arguments include lists or numbers.
func timerArgsCall(args map[string]any) api.ToolCall {
	a := api.NewToolCallFunctionArguments()
	for k, v := range args {
		a.Set(k, v)
	}
	return api.ToolCall{ID: "timer-1", Function: api.ToolCallFunction{Name: "timer", Arguments: a}}
}

func TestPersonaSetsSeveralTimersInOneCall(t *testing.T) {
	h := newTimerHarness(t)
	list := timerArgsCall(map[string]any{"action": "set", "timers": []any{
		map[string]any{"in": "10m", "label": "tea"},
		map[string]any{"at": "5pm", "label": "laundry"},
	}})
	r := h.turn(false, "Tea in ten and laundry at five.", replies(batch(list)))
	if r.err != nil || !slices.Equal(r.spoken, []string{"Set 2 timers: tea and laundry."}) {
		t.Fatalf("spoken = %q, err %v", r.spoken, r.err)
	}
	if n := len(r.added); n < 2 || r.added[n-2].Content != "Timer 1 is set, due 4:10 PM. Timer 2 is set, due 5:00 PM." {
		t.Fatalf("saved %+v", r.added)
	}

	// Separate set calls in one batch are set together too.
	r = h.turn(false, "Three reminders, please.", replies(batch(
		timerToolCall("action", "set", "at", "6pm", "label", "oven"),
		timerToolCall("action", "set", "at", "7pm", "label", "plants"),
		timerToolCall("action", "set", "at", "8pm", "label", "lights"),
	)))
	if r.err != nil || !slices.Equal(r.spoken, []string{"Set 3 reminders: oven, plants and lights."}) {
		t.Fatalf("spoken = %q, err %v", r.spoken, r.err)
	}
	if n := len(h.p.Timers.List()); n != 5 {
		t.Fatalf("%d timers, want 5", n)
	}

	// A bad item is named; the rest are set.
	r = h.turn(false, "Two more.", replies(batch(
		timerToolCall("action", "set", "in", "5m", "label", "eggs"),
		timerToolCall("action", "set", "at", "whenever", "label", "nap"),
	)))
	if want := "Timer set for 5 minutes: eggs. I couldn't read whenever as a time, so nap was not set."; r.err != nil || !slices.Equal(r.spoken, []string{want}) {
		t.Fatalf("spoken = %q, err %v; want %q", r.spoken, r.err, want)
	}
	if n := len(h.p.Timers.List()); n != 6 {
		t.Fatalf("%d timers, want 6", n)
	}

	r = h.turn(false, "Cancel the oven, plants and the bread.", replies(batch(timerArgsCall(map[string]any{"action": "cancel", "ids": []any{"oven", "4", "bread"}}))))
	if want := "Cancelled the reminder for oven and the reminder for plants. I have no timer matching bread."; r.err != nil || !slices.Equal(r.spoken, []string{want}) {
		t.Fatalf("spoken = %q, err %v; want %q", r.spoken, r.err, want)
	}
	if n := len(h.p.Timers.List()); n != 4 {
		t.Fatalf("%d timers left, want 4", n)
	}
}

func TestRepeatingTimerFiresEachIntervalAndStops(t *testing.T) {
	h := newTimerHarness(t)
	h.p.StartTimers()
	r := h.turn(false, "Remind me to stretch every 15 minutes, three times.", replies(batch(timerArgsCall(map[string]any{"action": "set", "every": "15m", "count": float64(3), "label": "stretch"}))))
	if r.err != nil || !slices.Equal(r.spoken, []string{"Set 3 timers, every 15 minutes until 4:45 PM: stretch."}) {
		t.Fatalf("spoken = %q, err %v", r.spoken, r.err)
	}
	if want := "Timer 1 is set, due 4:15 PM. It repeats every 15 minutes, 3 times in all, the last at 4:45 PM."; r.added[len(r.added)-2].Content != want {
		t.Fatalf("saved result %q, want %q", r.added[len(r.added)-2].Content, want)
	}
	if list := h.p.Timers.List(); len(list) != 1 {
		t.Fatalf("a repeat is %d timers, want one", len(list))
	}
	for range 5 {
		h.clock.jump(15 * time.Minute)
	}
	var at []time.Time
	for _, f := range h.firedEvents() {
		at = append(at, f.DueAt)
	}
	start := time.Date(2026, 11, 28, 16, 0, 0, 0, time.UTC)
	want := []time.Time{start.Add(15 * time.Minute), start.Add(30 * time.Minute), start.Add(45 * time.Minute)}
	if !slices.EqualFunc(at, want, time.Time.Equal) {
		t.Fatalf("fired at %v, want %v", at, want)
	}
	if n := len(h.p.Timers.List()); n != 0 {
		t.Fatalf("%d timers left after the last time", n)
	}
}

func TestRepeatForAPeriodCountsItsTimesAndListsOnce(t *testing.T) {
	h := newTimerHarness(t)
	r := h.turn(false, "Every 15 minutes for the next 5 hours, draw a boat.", replies(batch(timerArgsCall(map[string]any{"action": "set", "every": "15m", "for": "5 hours", "prompt": "draw a boat"}))))
	if r.err != nil || !slices.Equal(r.spoken, []string{"Scheduled 20 times, every 15 minutes until 9:00 PM: draw a boat."}) {
		t.Fatalf("spoken = %q, err %v", r.spoken, r.err)
	}
	r = h.turn(false, "What timers do I have?", replies(batch(timerToolCall("action", "list"))))
	if want := "One timer: number 1, 15 minute timer, 15 minutes left, then every 15 minutes until 9:00 PM."; r.err != nil || !slices.Equal(r.spoken, []string{want}) {
		t.Fatalf("spoken = %q, err %v; want %q", r.spoken, r.err, want)
	}
}

func TestRepeatsWithNoEndShareWhatTheCapLeaves(t *testing.T) {
	h := newTimerHarness(t)
	r := h.turn(false, "Every hour, remind me to stand.", replies(batch(timerToolCall("action", "set", "every", "1h", "label", "stand"))))
	if want := "Set 100 timers, every 1 hour until Wednesday 2 December at 8:00 PM: stand."; r.err != nil || !slices.Equal(r.spoken, []string{want}) {
		t.Fatalf("spoken = %q, err %v; want %q", r.spoken, r.err, want)
	}
	if list := h.p.Timers.List(); len(list) != 1 || list[0].Left != 100 {
		t.Fatalf("a repeat with no end = %+v, want 100 times", list)
	}
	list := timerArgsCall(map[string]any{"action": "set", "timers": []any{
		map[string]any{"every": "1h", "label": "a"},
		map[string]any{"every": "2h", "label": "b"},
		map[string]any{"in": "5m", "every": "5m", "count": float64(20), "label": "c"},
	}})
	if r := h.turn(false, "Three more.", replies(batch(list))); r.err != nil || len(r.spoken) != 1 {
		t.Fatalf("spoken = %q, err %v", r.spoken, r.err)
	}
	total := 0
	for _, x := range h.p.Timers.List() {
		if x.Label != "stand" {
			total += x.Left
		}
	}
	if total > 100 {
		t.Fatalf("one set goes off %d times, over the cap", total)
	}
}

func TestRepeatOverTheCapSetsNothing(t *testing.T) {
	h := newTimerHarness(t)
	for _, tc := range []struct {
		call api.ToolCall
		want string
	}{
		{timerArgsCall(map[string]any{"action": "set", "every": "1m", "for": "3 hours", "label": "ping"}), "That would go off 180 times, and I can set at most 100 at once, so no timer was set."},
		{timerArgsCall(map[string]any{"action": "set", "timers": []any{
			map[string]any{"every": "5m", "count": float64(60)},
			map[string]any{"every": "10m", "count": float64(50)},
		}}), "That would go off 110 times, and I can set at most 100 at once, so no timer was set."},
		{timerArgsCall(map[string]any{"action": "set", "every": "30s", "count": float64(3)}), "A timer can repeat at most once a minute, so no timer was set."},
		{timerArgsCall(map[string]any{"action": "set", "in": "1h", "every": "15m", "for": "30m"}), "That repeat ends before it would first go off, so no timer was set."},
	} {
		r := h.turn(false, "Set it.", replies(batch(tc.call)))
		if r.err != nil || !slices.Equal(r.spoken, []string{tc.want}) {
			t.Fatalf("spoken = %q, err %v; want %q", r.spoken, r.err, tc.want)
		}
	}
	if n := len(h.p.Timers.List()); n != 0 {
		t.Fatalf("%d timers set, want none", n)
	}
}

func TestCancellingARepeatStopsTheRest(t *testing.T) {
	h := newTimerHarness(t)
	h.p.StartTimers()
	r := h.turn(false, "Every ten minutes, remind me to drink water.", replies(batch(timerToolCall("action", "set", "every", "10m", "until", "6pm", "label", "water"))))
	if r.err != nil || !slices.Equal(r.spoken, []string{"Set 12 timers, every 10 minutes until 6:00 PM: water."}) {
		t.Fatalf("spoken = %q, err %v", r.spoken, r.err)
	}
	h.clock.jump(10 * time.Minute)
	h.awaitSpoken("Timer: water.")
	r = h.turn(false, "Stop the water reminders.", replies(batch(timerToolCall("action", "cancel", "id", "water"))))
	if r.err != nil || !slices.Equal(r.spoken, []string{"Cancelled the timer for water."}) {
		t.Fatalf("spoken = %q, err %v", r.spoken, r.err)
	}
	for range 3 {
		h.clock.jump(10 * time.Minute)
	}
	if n := len(h.firedEvents()); n != 1 {
		t.Fatalf("fired %d times, want once before the cancel", n)
	}
}

func TestEditingARepeatMovesItsNextTime(t *testing.T) {
	h := newTimerHarness(t)
	h.p.StartTimers()
	h.turn(false, "Every 15 minutes, three times.", replies(batch(timerArgsCall(map[string]any{"action": "set", "every": "15m", "count": float64(3), "label": "stretch"}))))
	r := h.turn(false, "Make the first one in five.", replies(batch(timerToolCall("action", "edit", "id", "stretch", "in", "5m"))))
	if r.err != nil || !slices.Equal(r.spoken, []string{"Reset the timer for stretch to 5 minutes."}) {
		t.Fatalf("spoken = %q, err %v", r.spoken, r.err)
	}
	list := h.p.Timers.List()
	if len(list) != 1 || list[0].Every != 15*time.Minute || list[0].Left != 3 || !list[0].LastAt().Equal(h.clock.Now().Add(35*time.Minute)) {
		t.Fatalf("timers = %+v", list)
	}
}

func TestTimerCutOffSaysSo(t *testing.T) {
	h := newTimerHarness(t)
	cut := []api.ChatResponse{{Message: api.Message{Role: "assistant", ToolCalls: []api.ToolCall{timerToolCall("action", "set", "in", "5m")}}, Done: true, DoneReason: "length"}}
	r := h.turn(false, "Set lots of timers.", replies(cut))
	if r.err != nil || !slices.Equal(r.spoken, []string{timerCutOffLine}) {
		t.Fatalf("spoken = %q, err %v", r.spoken, r.err)
	}
}

func TestRepeatPromptWaitsOnceAndCancelDropsIt(t *testing.T) {
	h := newTimerHarness(t)
	set, err := h.p.Timers.Add(timers.Timer{DueAt: h.clock.Now().Add(time.Hour), Every: 15 * time.Minute, Left: 4, Prompt: "draw a boat"})
	if err != nil {
		t.Fatal(err)
	}
	h.p.promptFired(timers.Fired{Timer: set})
	h.p.promptFired(timers.Fired{Timer: set})
	h.p.promptMu.Lock()
	waiting := len(h.p.duePrompts)
	h.p.promptMu.Unlock()
	if waiting != 1 {
		t.Fatalf("%d prompts waiting, want the repeat's one", waiting)
	}
	if cancelled, _, err := h.p.CancelTimer(set.ID); err != nil || cancelled == nil {
		t.Fatalf("cancel = %+v, %v", cancelled, err)
	}
	if h.p.DuePromptWaiting() {
		t.Fatal("a cancelled repeat left its prompt waiting")
	}
}

func TestMixedTimerCallsSettleInOrder(t *testing.T) {
	h := newTimerHarness(t)
	if _, err := h.p.Timers.Set(h.clock.Now().Add(time.Hour), "bread", time.Hour); err != nil {
		t.Fatal(err)
	}
	r := h.turn(false, "Set a tea timer, move the bread and cancel the oven.", replies(batch(
		timerToolCall("action", "set", "in", "10m", "label", "tea"),
		timerToolCall("action", "edit", "id", "bread", "in", "30m"),
		timerToolCall("action", "cancel", "id", "oven"),
	)))
	want := "Timer set for 10 minutes: tea. Reset the timer for bread to 30 minutes. I have no timer matching oven."
	if r.err != nil || !slices.Equal(r.spoken, []string{want}) {
		t.Fatalf("spoken = %q, err %v; want %q", r.spoken, r.err, want)
	}
	n := len(r.added)
	if n < 5 {
		t.Fatalf("saved %+v", r.added)
	}
	call := r.added[n-5]
	if len(call.ToolCalls) != 3 || call.ToolCalls[1].Arguments != `{"action":"edit","id":"bread","in":"30m"}` {
		t.Fatalf("saved calls = %+v", call.ToolCalls)
	}
	for i, result := range r.added[n-4 : n-1] {
		if result.Role != "tool" || result.ToolCallID != call.ToolCalls[i].ID {
			t.Fatalf("result %d = %+v", i, result)
		}
	}
	if r.added[n-2].Content != "I have no timer matching oven." {
		t.Fatalf("last result = %q", r.added[n-2].Content)
	}
}

func TestEveryTimerRefusalSaysWhatWentWrong(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range []brain.TimerRefusal{brain.TimerMalformed, brain.TimerNotAlone, brain.TimerIncomplete, brain.TimerNotOffered, ""} {
		line := timerRefusalLine(r)
		if line == controlFailedLine || seen[line] && r != "" {
			t.Errorf("refusal %q says %q", r, line)
		}
		seen[line] = true
	}
	h := newTimerHarness(t)
	if line, _ := h.p.settleTimer(nil, "", ""); line == controlFailedLine {
		t.Errorf("no call says %q", line)
	}
}
