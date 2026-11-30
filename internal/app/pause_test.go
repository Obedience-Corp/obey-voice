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
