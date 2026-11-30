package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/standby"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/stt"
)

// listeningSTT hears nothing: every turn listens until it is stopped.
type listeningSTT struct{ started chan struct{} }

func (s *listeningSTT) Available() bool { return true }
func (s *listeningSTT) Start(context.Context) (stt.Session, error) {
	s.started <- struct{}{}
	return &appPauseSession{events: make(chan stt.Event)}, nil
}

type gatePauser struct {
	gate            *standby.Gate
	paused, resumed chan struct{}
}

func (g gatePauser) Turn(ctx context.Context) (context.Context, func() bool) { return g.gate.Turn(ctx) }
func (g gatePauser) Park(ctx context.Context) bool {
	return g.gate.Park(ctx, func() { g.paused <- struct{}{} }, func() { g.resumed <- struct{}{} })
}

// Stopping a turn used to mean one thing, shutting down, and the loop returned.
// Being asked to stand aside stops the turn too, and the loop has to survive
// it, wait, and listen again.
func TestStandingAsidePausesTheVoiceLoopWithoutEndingIt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	source := &listeningSTT{started: make(chan struct{}, 8)}
	bus := events.NewBus()
	var complaints []string
	events.Subscribe(bus, func(e events.Error) { complaints = append(complaints, e.Message) })
	events.Subscribe(bus, func(e events.Info) { complaints = append(complaints, e.Message) })
	p := &pipeline.Pipeline{Brain: &appTestBrain{}, STT: source, Events: bus}
	pause := gatePauser{gate: standby.NewGate(), paused: make(chan struct{}, 2), resumed: make(chan struct{}, 2)}

	ended := make(chan error, 1)
	go func() { ended <- RunPausable(ctx, p, strings.NewReader(""), false, true, pause) }()
	wait := func(what string, ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case err := <-ended:
			t.Fatalf("the loop ended (%v) while waiting for %s", err, what)
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for %s", what)
		}
	}

	wait("the first turn to listen", source.started)
	holdCtx, stopWaiting := context.WithTimeout(ctx, 3*time.Second)
	defer stopWaiting()
	if !pause.gate.Hold(holdCtx) {
		t.Fatal("the loop did not park")
	}
	wait("the pause", pause.paused)
	select {
	case <-source.started:
		t.Fatal("the loop listened while it was held aside")
	case err := <-ended:
		t.Fatalf("standing aside ended the loop: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	pause.gate.Release()
	wait("the resume", pause.resumed)
	wait("the loop to listen again", source.started)
	if len(complaints) != 0 {
		t.Fatalf("standing aside was reported as a failure: %q", complaints)
	}

	cancel()
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the loop did not shut down")
	}
}

// lapsingRest lets the loop listen for a moment at a time: nobody ever speaks,
// so every listen lapses.
type lapsingRest struct{ rests chan struct{} }

func (r lapsingRest) Rest(ctx context.Context, idle func()) (context.Context, func() bool, bool) {
	idle()
	select {
	case r.rests <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, false
	}
	listen, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	return listen, func() bool {
		lapsed := listen.Err() != nil && ctx.Err() == nil
		cancel()
		return lapsed
	}, true
}

// An assistant that is asleep listens only when there is a reason to, and
// stops when nobody turns out to be speaking to it. That stop is not a failed
// turn and not a shutdown.
func TestListeningThatLapsesReturnsTheLoopToResting(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	source := &listeningSTT{started: make(chan struct{}, 64)}
	bus := events.NewBus()
	var complaints []string
	events.Subscribe(bus, func(e events.Error) { complaints = append(complaints, e.Message) })
	events.Subscribe(bus, func(e events.Info) { complaints = append(complaints, e.Message) })
	p := &pipeline.Pipeline{Brain: &appTestBrain{}, STT: source, Events: bus}
	rest := lapsingRest{rests: make(chan struct{})}

	ended := make(chan error, 1)
	go func() { ended <- RunWith(ctx, p, strings.NewReader(""), false, true, Hooks{Rest: rest}) }()
	// More rounds than the three failures that switch a voice loop to text.
	for round := range 6 {
		select {
		case <-rest.rests:
		case err := <-ended:
			t.Fatalf("the loop ended (%v) in round %d", err, round)
		case <-time.After(3 * time.Second):
			t.Fatalf("round %d: the loop did not go back to resting", round)
		}
	}
	if len(complaints) != 0 {
		t.Fatalf("lapsed listening was reported as a failure: %q", complaints)
	}
	cancel()
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the loop did not shut down while resting")
	}
}

// "Stop" and "good night" end a conversation someone sat down to have. An
// assistant left running as a service hears them as ordinary speech.
func TestSpokenGoodbyesDoNotEndALoopThatStaysRunning(t *testing.T) {
	for _, phrase := range []string{"Stop.", "Good night!", "goodbye", "That's all."} {
		cmd := NormalizeCommand(phrase)
		if !(Hooks{}).endsOn(cmd) {
			t.Errorf("%q does not end an ordinary conversation", phrase)
		}
		if (Hooks{StayRunning: true}).endsOn(cmd) {
			t.Errorf("%q ends a loop that stays running", phrase)
		}
	}
	if (Hooks{}).endsOn(NormalizeCommand("What time is it?")) {
		t.Error("an ordinary question ends the conversation")
	}
}
