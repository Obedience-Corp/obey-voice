package pipeline

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
)

// timerKeepingBrain is a brain with timers of its own, as the obey brain has.
type timerKeepingBrain struct {
	brain.Provider
	mu        sync.Mutex
	sink      brain.TimerSink
	cancelled []string
}

func (b *timerKeepingBrain) BindTimers(sink brain.TimerSink) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sink = sink
}
func (b *timerKeepingBrain) RemoteTimers() []brain.RemoteTimer { return nil }
func (b *timerKeepingBrain) CancelRemoteTimer(_ context.Context, id string) (*brain.RemoteTimer, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cancelled = append(b.cancelled, id)
	return &brain.RemoteTimer{ID: id, Label: "tea"}, nil
}
func (b *timerKeepingBrain) bound() brain.TimerSink {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sink
}

// The brain's timers show in the panel beside voice's, fire with the same
// notice, chime and spoken line, and cancel from voice by number or label.
func TestBrainTimersJoinVoicesTimers(t *testing.T) {
	h := newTimerHarness(t)
	keeper := &timerKeepingBrain{Provider: h.p.Brain}
	h.p.Brain = keeper
	h.p.StartTimers()
	sink := keeper.bound()
	if sink == nil {
		t.Fatal("brain's timers not bound")
	}
	if _, err := h.p.Timers.Set(h.clock.Now().Add(30*time.Minute), "laundry", 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	sink.RemoteTimersChanged([]brain.RemoteTimer{{ID: "1", Label: "tea", DueAt: h.clock.Now().Add(10 * time.Minute), Length: 10 * time.Minute}})
	views := h.p.TimerViews()
	if len(views) != 2 || views[0].ID != "obey:1" || views[0].Label != "tea" || views[1].Label != "laundry" {
		t.Fatalf("views = %+v", views)
	}

	sink.RemoteTimerFired(brain.RemoteTimerFired{ID: "1", Label: "tea", DueAt: h.clock.Now()})
	got := h.firedEvents()
	if len(got) != 1 || got[0].ID != "obey:1" || got[0].Message != "Timer: tea." {
		t.Fatalf("fired = %+v", got)
	}
	h.awaitSpoken("Timer: tea.")

	if cancelled, _, err := h.p.CancelTimer("tea"); err != nil || cancelled == nil || cancelled.ID != "obey:1" {
		t.Fatalf("cancel by label = %+v, %v", cancelled, err)
	}
	if cancelled, _, err := h.p.CancelTimer("laundry"); err != nil || cancelled == nil || cancelled.Label != "laundry" {
		t.Fatalf("cancel voice's own = %+v, %v", cancelled, err)
	}
	if _, _, err := h.p.CancelTimer("obey:7"); err != nil {
		t.Fatal(err)
	}
	keeper.mu.Lock()
	cancelled := append([]string(nil), keeper.cancelled...)
	keeper.mu.Unlock()
	if len(cancelled) != 2 || cancelled[0] != "1" || cancelled[1] != "7" {
		t.Fatalf("brain cancels = %v", cancelled)
	}

	// A replaced brain's timers are no longer shown or announced.
	h.p.Brain = keeper.Provider
	h.p.bindRemoteTimers()
	if keeper.bound() != nil {
		t.Fatal("replaced brain still bound")
	}
	sink.RemoteTimerFired(brain.RemoteTimerFired{ID: "2", Label: "late"})
	if n := len(h.firedEvents()); n != 1 {
		t.Fatalf("replaced brain's reminder announced; fired = %d", n)
	}
	for _, v := range h.p.TimerViews() {
		if v.ID == "obey:1" {
			t.Fatalf("replaced brain's timer still shown: %+v", v)
		}
	}
}

// A brain's timer with a prompt is handled as voice's own: shown at once with
// its prompt, and the prompt waits to run as a turn at the next idle point
// instead of being spoken as a reminder.
func TestBrainTimerPromptRunsAsVoicesTurn(t *testing.T) {
	h := newTimerHarness(t)
	keeper := &timerKeepingBrain{Provider: h.p.Brain}
	h.p.Brain = keeper
	h.p.StartTimers()
	sink := keeper.bound()
	sink.RemoteTimerFired(brain.RemoteTimerFired{ID: "5", Label: "build", DueAt: h.clock.Now(), Prompt: "check the build", Persona: "nora"})
	got := h.firedEvents()
	if len(got) != 1 || got[0].ID != "obey:5" || got[0].Prompt != "check the build" {
		t.Fatalf("fired = %+v", got)
	}
	if !h.p.DuePromptWaiting() {
		t.Fatal("the prompt is not waiting to run")
	}
	due, ok := h.p.takeDuePrompt()
	if !ok || due.Prompt != "check the build" || due.Persona != "nora" {
		t.Fatalf("due prompt = %+v", due)
	}
}
