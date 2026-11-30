package pipeline

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// The persona starts a stopwatch, reads it, and stops it; the host says how
// long it ran and the display hears each change.
func TestPersonaTimesSomethingWithAStopwatch(t *testing.T) {
	h := newTimerHarness(t)
	var mu sync.Mutex
	var seen []events.TimersChanged
	events.Subscribe(h.p.Events, func(e events.TimersChanged) {
		mu.Lock()
		seen = append(seen, e)
		mu.Unlock()
	})
	if _, err := h.p.Timers.Set(h.clock.Now().Add(time.Hour), "tea", time.Hour); err != nil {
		t.Fatal(err)
	}

	r := h.turn(false, "Time my run.", replies(batch(timerToolCall("action", "start_stopwatch", "label", "run"))))
	if r.err != nil || !slices.Equal(r.spoken, []string{"Stopwatch started: run."}) {
		t.Fatalf("start: spoken %q, err %v", r.spoken, r.err)
	}
	if n := len(r.added); n < 2 || r.added[n-2].Content != "Stopwatch 2 started at 4:00 PM." {
		t.Fatalf("start result kept for the model = %+v", r.added)
	}
	watches := h.p.Timers.Stopwatches()
	if len(watches) != 1 || watches[0].Label != "run" || !watches[0].StartedAt.Equal(h.clock.Now()) {
		t.Fatalf("stopwatches = %+v", watches)
	}

	h.clock.jump(2*time.Minute + 5*time.Second)
	for _, tc := range []struct{ say, want string }{
		{"How long have I been running?", "One timer and one stopwatch: number 1, tea, 57 minutes 55 seconds left; number 2, stopwatch for run, 2 minutes 5 seconds so far."},
		{"Stop the walk stopwatch.", "I have no stopwatch matching walk."},
	} {
		call := timerToolCall("action", "list")
		if tc.say == "Stop the walk stopwatch." {
			call = timerToolCall("action", "stop_stopwatch", "id", "walk")
		}
		r := h.turn(false, tc.say, replies(batch(call)))
		if r.err != nil || !slices.Equal(r.spoken, []string{tc.want}) {
			t.Fatalf("%s: spoken %q, want %q", tc.say, r.spoken, tc.want)
		}
	}

	h.clock.jump(10 * time.Minute)
	r = h.turn(false, "Stop.", replies(batch(timerToolCall("action", "cancel", "id", "2"))))
	want := "Stopped the stopwatch for run at 12 minutes 5 seconds."
	if r.err != nil || !slices.Equal(r.spoken, []string{want}) {
		t.Fatalf("stop: spoken %q, want %q", r.spoken, want)
	}
	if n := len(r.added); n < 2 || r.added[n-2].Content != want {
		t.Fatalf("stop result kept for the model = %+v", r.added)
	}
	if left := h.p.Timers.Stopwatches(); len(left) != 0 {
		t.Fatalf("still running: %+v", left)
	}
	r = h.turn(false, "Stop the stopwatch.", replies(batch(timerToolCall("action", "stop_stopwatch"))))
	if !slices.Equal(r.spoken, []string{noStopwatchLine}) {
		t.Fatalf("stop with none running: %q", r.spoken)
	}

	var started, stopped bool
	mu.Lock()
	defer mu.Unlock()
	for _, e := range seen {
		if len(e.Stopwatches) == 1 && e.Stopwatches[0].Label == "run" {
			started = true
		}
		if started && len(e.Stopwatches) == 0 {
			stopped = true
		}
	}
	if !started || !stopped {
		t.Fatalf("the display missed a change: %+v", seen)
	}
}
