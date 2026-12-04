package standby

import (
	"context"
	"testing"
	"time"
)

// loop is a stand-in for the voice loop: one long turn after another, parked
// between them whenever it is held.
type loop struct {
	gate            *Gate
	pauses, resumes chan struct{}
	done            chan struct{}
}

func startLoop(t *testing.T, gate *Gate) *loop {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	l := &loop{gate: gate, pauses: make(chan struct{}, 8), resumes: make(chan struct{}, 8), done: make(chan struct{})}
	go func() {
		defer close(l.done)
		for {
			if !gate.Park(ctx, func() { l.pauses <- struct{}{} }, func() { l.resumes <- struct{}{} }) {
				return
			}
			turnCtx, done := gate.Turn(ctx)
			<-turnCtx.Done() // a turn listens until something stops it
			if !done() {
				return // not asked to stand aside: shut down
			}
		}
	}()
	t.Cleanup(func() { cancel(); <-l.done })
	return l
}

func within(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func never(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("%s happened", what)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestHoldStopsTheTurnAndReturnsOnceTheLoopIsParked(t *testing.T) {
	gate := NewGate()
	l := startLoop(t, gate)

	if !gate.Hold(t.Context()) {
		t.Fatal("hold returned before the loop parked")
	}
	// Parked is reported after pause has run: that is the promise that the
	// microphone is already released when the chat opens its own.
	select {
	case <-l.pauses:
	default:
		t.Fatal("hold returned before the loop had paused")
	}
	never(t, "a resume while held", l.resumes)
	select {
	case <-l.done:
		t.Fatal("standing aside ended the loop")
	default:
	}

	gate.Release()
	within(t, "the resume", l.resumes)

	// And it can be done again: the loop went back to taking turns.
	if !gate.Hold(t.Context()) {
		t.Fatal("second hold did not park the loop")
	}
	within(t, "the second pause", l.pauses)
	gate.Release()
	within(t, "the second resume", l.resumes)
}

func TestTheLoopStaysParkedUntilTheLastHolderLetsGo(t *testing.T) {
	gate := NewGate()
	l := startLoop(t, gate)
	gate.Hold(t.Context())
	gate.Hold(t.Context())
	within(t, "the pause", l.pauses)
	never(t, "a second pause for a second holder", l.pauses)

	gate.Release()
	never(t, "a resume with a holder left", l.resumes)
	gate.Release()
	within(t, "the resume", l.resumes)
	gate.Release() // one too many must not go negative and block the next hold
	if gate.Held() {
		t.Fatal("gate is held after every holder let go")
	}
}

func TestATurnStartedWhileHeldEndsAtOnce(t *testing.T) {
	gate := NewGate()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if gate.Hold(ctx) {
		t.Fatal("hold reported parked with no loop running")
	}
	turnCtx, done := gate.Turn(t.Context())
	if turnCtx.Err() == nil {
		t.Fatal("a turn ran while the loop was held")
	}
	if !done() {
		t.Fatal("the turn was not reported as interrupted")
	}
}

func TestATurnThatEndsOnItsOwnIsNotAnInterruption(t *testing.T) {
	gate := NewGate()
	_, done := gate.Turn(t.Context())
	if done() {
		t.Fatal("an ordinary turn was reported as interrupted")
	}
	if !gate.Park(t.Context(), func() { t.Fatal("paused with nobody holding") }, nil) {
		t.Fatal("park refused with nobody holding")
	}
}
