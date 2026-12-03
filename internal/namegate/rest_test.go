package namegate

import (
	"context"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/summon"
)

func restFor(t *testing.T, window time.Duration) (*Rest, *summon.Gate, *events.Bus, *[]time.Duration) {
	t.Helper()
	gate, err := summon.NewGate("Nora", nil, summon.WithWake(window), summon.WithFollowUp(window))
	if err != nil {
		t.Fatal(err)
	}
	var kept []time.Duration
	r := &Rest{
		Gate:       gate,
		ListenFrom: func(back time.Duration) bool { kept = append(kept, back); return true },
		Check:      300 * time.Millisecond,
	}
	bus := events.NewBus()
	t.Cleanup(r.Follow(bus))
	return r, gate, bus, &kept
}

type rested struct {
	listen context.Context
	lapsed func() bool
	ok     bool
}

func rest(r *Rest, ctx context.Context, idle func()) <-chan rested {
	out := make(chan rested, 1)
	go func() {
		listen, lapsed, ok := r.Rest(ctx, idle)
		out <- rested{listen, lapsed, ok}
	}()
	return out
}

func soon[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

// Asleep, the loop does not listen at all. The keyword listener hearing a
// name starts one utterance of recognition, from before the name, and that
// is all it does: it does not put the assistant in the conversation.
func TestAsleepNothingIsRecognisedUntilTheNameIsHeard(t *testing.T) {
	r, gate, bus, kept := restFor(t, time.Minute)
	resting := rest(r, t.Context(), nil)
	select {
	case <-resting:
		t.Fatal("the loop listened with nobody having said the name")
	case <-time.After(100 * time.Millisecond):
	}

	bus.Emit(events.NameHeard{Name: "nora", At: time.Now()})
	got := soon(t, "the loop to listen after the name", resting)
	if !got.ok || got.listen.Err() != nil {
		t.Fatal("hearing the name did not start listening")
	}
	if len(*kept) != 1 || (*kept)[0] != DefaultPreRoll {
		t.Fatalf("audio kept from before the name: %v, want one %v", *kept, DefaultPreRoll)
	}
	if !gate.AwakeUntil().IsZero() || gate.Veto("what time is it") == "" {
		t.Fatal("the keyword listener put the assistant in the conversation by itself")
	}

	// A word that only sounded like the name: nothing follows, and the
	// listening ends by itself.
	soon(t, "listening to lapse", got.listen.Done())
	if !got.lapsed() {
		t.Fatal("listening that nobody spoke into was not reported as lapsed")
	}
}

func TestSpeechInProgressAndARepliedTurnAreNotCutOff(t *testing.T) {
	r, _, bus, _ := restFor(t, time.Minute)
	resting := rest(r, t.Context(), nil)
	bus.Emit(events.NameHeard{At: time.Now()})
	got := soon(t, "listening", resting)

	// Still mid-sentence when the check runs out.
	bus.Emit(events.STTPhase{Phase: "hearing"})
	time.Sleep(2 * r.Check)
	if got.listen.Err() != nil {
		t.Fatal("listening ended while someone was speaking")
	}
	// The sentence was for the assistant: it thinks, and the turn is its own.
	bus.Emit(events.STTPhase{Phase: "transcribing"})
	bus.Emit(events.ThinkingStarted{})
	bus.Emit(events.STTPhase{Phase: "listening"})
	time.Sleep(hearingGrace + 2*r.Check)
	if got.listen.Err() != nil {
		t.Fatal("a turn that is replying was stopped")
	}
	if got.lapsed() {
		t.Fatal("a turn that replied was reported as lapsed")
	}
}

// Awake, turns run as they always did, until the gate's windows close.
func TestAwakeItListensUntilTheWindowsClose(t *testing.T) {
	// Wide margins: the assertions sit 300ms from either edge of a window,
	// because a loaded machine oversleeps.
	r, gate, _, kept := restFor(t, 900*time.Millisecond)
	gate.Woke()
	got := soon(t, "listening while awake", rest(r, t.Context(), nil))
	if len(*kept) != 0 {
		t.Fatal("an ordinary turn was started from earlier audio")
	}
	time.Sleep(600 * time.Millisecond)
	gate.ReplyEnded() // a reply keeps it awake longer: until 1500ms
	time.Sleep(600 * time.Millisecond)
	if got.listen.Err() != nil {
		t.Fatal("it fell asleep inside the follow-up window")
	}
	soon(t, "the windows to close", got.listen.Done())
	if !got.lapsed() {
		t.Fatal("falling asleep was not reported as lapsed")
	}

	// And then it is asleep again.
	select {
	case <-rest(r, t.Context(), nil):
		t.Fatal("it listened after falling asleep")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestRestingEndsWithItsContextAndKeepsDoingIdleWork(t *testing.T) {
	r, _, _, _ := restFor(t, time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	idled := make(chan struct{}, 8)
	resting := rest(r, ctx, func() { idled <- struct{}{} })
	soon(t, "idle work on the way in", idled)
	soon(t, "idle work while asleep", idled)
	cancel()
	if got := soon(t, "resting to end", resting); got.ok {
		t.Fatal("resting reported it should listen after its context ended")
	}
}

func TestAnOldHitDoesNotWakeIt(t *testing.T) {
	r, _, bus, _ := restFor(t, time.Minute)
	bus.Emit(events.NameHeard{At: time.Now().Add(-2 * staleHit)})
	select {
	case <-rest(r, t.Context(), nil):
		t.Fatal("a name heard long ago started listening")
	case <-time.After(100 * time.Millisecond):
	}
}

// A keyword listener that has died must not leave the assistant deaf.
func TestDisabledItRecognisesEverythingAgain(t *testing.T) {
	r, _, _, kept := restFor(t, time.Minute)
	resting := rest(r, t.Context(), nil)
	r.Disable()
	got := soon(t, "listening once the listener is gone", resting)
	if !got.ok || len(*kept) != 0 {
		t.Fatal("disabling did not hand back an ordinary turn")
	}
	time.Sleep(2 * r.Check)
	if got.listen.Err() != nil || got.lapsed() {
		t.Fatal("an ordinary turn was given a deadline")
	}
	again := soon(t, "the next turn", rest(r, t.Context(), nil))
	if !again.ok || again.listen.Err() != nil {
		t.Fatal("it rested again with no listener")
	}
}

// Whoever shows what the assistant is doing is told when it falls asleep and
// when it starts recognising again, once each.
func TestItTellsWhenItFallsAsleepAndWhenItWakes(t *testing.T) {
	r, _, bus, _ := restFor(t, time.Minute)
	told := make(chan bool, 4)
	r.Asleep = func(asleep bool) { told <- asleep }
	resting := rest(r, t.Context(), nil)
	if !soon(t, "being told it fell asleep", told) {
		t.Fatal("told it woke before it slept")
	}
	bus.Emit(events.NameHeard{Name: "nora", At: time.Now()})
	got := soon(t, "the loop to listen after the name", resting)
	if soon(t, "being told it woke", told) {
		t.Fatal("told it fell asleep twice")
	}
	got.lapsed()
	select {
	case again := <-told:
		t.Fatalf("told %v with nothing having changed", again)
	default:
	}
}
