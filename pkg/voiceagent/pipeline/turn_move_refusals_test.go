package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/job"
)

// Any typed message moves a running turn, whoever it addresses.
func TestAnyTypedMessageMovesTheRunningTurn(t *testing.T) {
	c := newMovingConversation(t)
	c.holdTurn()
	if err := c.p.OfferTurnMove("Anika, how is it going?"); err != nil {
		t.Fatalf("a message to the working persona did not move her turn: %v", err)
	}
	if err := <-c.turn; err != nil {
		t.Fatalf("moved turn returned %v", err)
	}
	if err := c.anika.holdErr(); err != nil {
		t.Fatalf("the moved request was stopped: %v", err)
	}
	c.movedJob()
	close(c.anika.release)
}

// With background workers off the turn is not moved, and the caller is told
// why; the turn runs on until the caller stops it.
func TestTurnIsNotMovedWithWorkersOff(t *testing.T) {
	c := newMovingConversation(t)
	c.holdTurn()
	c.jobs.SetEnabled(false)
	if err := c.p.OfferTurnMove("Anika, how is it going?"); !errors.Is(err, job.ErrDisabled) {
		t.Fatalf("offer answered %v, want %v", err, job.ErrDisabled)
	}
	if err := c.anika.holdErr(); err != nil {
		t.Fatalf("a refused move stopped the request: %v", err)
	}
	close(c.anika.release)
	if err := <-c.turn; err != nil {
		t.Fatal(err)
	}
	if len(c.jobs.Status()) != 0 {
		t.Fatalf("jobs = %+v", c.jobs.Status())
	}
}

// With no reply being written there is nothing to move, which is not a
// refusal.
func TestNoTurnToMoveIsNotARefusal(t *testing.T) {
	c := newMovingConversation(t)
	if err := c.p.OfferTurnMove("hello"); !errors.Is(err, ErrNoTurnToMove) {
		t.Fatalf("offer with no turn answered %v", err)
	}
}

// A move accepted whose job then cannot start stops the request as the turn
// would have, says why, and leaves the provider free for the next turn.
func TestMoveWhoseJobCannotStartStopsTheRequest(t *testing.T) {
	c := newMovingConversation(t)
	c.holdTurn()
	c.p.moves.accepted = func() { c.jobs.SetEnabled(false) }
	if err := c.p.OfferTurnMove("Anika, how is it going?"); err != nil {
		t.Fatalf("the move was refused before its job was started: %v", err)
	}
	if err := <-c.turn; !errors.Is(err, context.Canceled) {
		t.Fatalf("turn returned %v", err)
	}
	if err := c.waitHoldErr(); !errors.Is(err, context.Canceled) {
		t.Fatalf("held request ended with %v", err)
	}
	c.readMu.Lock()
	said := false
	for _, e := range c.errs {
		said = said || e.Stage == "job" && strings.Contains(e.Message, "could not move to the background")
	}
	c.readMu.Unlock()
	if !said {
		t.Fatalf("no reason was given: %+v", c.errs)
	}
	if c.p.liveBrainBusy() || len(c.jobs.Status()) != 0 {
		t.Fatalf("busy = %v, jobs = %+v", c.p.liveBrainBusy(), c.jobs.Status())
	}
	c.p.moves.accepted = nil
	c.jobs.SetEnabled(true)
	if err := c.p.RunTurnTextMode(t.Context(), "Anika, are you there?"); err != nil {
		t.Fatal(err)
	}
	if history := c.anika.History(); len(history) == 0 || history[len(history)-1].Content != "Noted." {
		t.Fatalf("the next turn did not run on the provider: %+v", history)
	}
}

// A moved reply holds no claim on its local model, so work spawned on that
// model by the turn after the move starts while the reply still runs.
func TestSpawnOnTheSameModelStartsBesideAMovedReply(t *testing.T) {
	c := newMovingConversation(t, job.WithMaxConcurrent(4))
	cfg := &config.Config{AgentName: "Anika", ActivePersona: "anika", BrainProvider: "ollama", OllamaHost: "http://127.0.0.1:11434", OllamaModel: "m"}
	c.p.Agency.mu.Lock()
	c.p.Agency.cfg = cfg
	c.p.Agency.mu.Unlock()
	c.holdTurn()
	c.move()
	c.movedJob()
	model, local := brainLocalModel(cfg)
	if !local {
		t.Fatal("the persona's model is not a local one")
	}
	started := make(chan struct{})
	spec := job.Spec{Task: "look it up", Run: func(context.Context) (string, error) {
		close(started)
		return "done", nil
	}}
	c.p.Agency.placeJob(t.Context(), &spec, model, local)
	if spec.Resource == "" {
		t.Fatal("the spawn was given no model resource")
	}
	if _, err := c.jobs.Start(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatalf("the spawn waited behind the moved reply: %+v", c.jobs.Status())
	}
	close(c.anika.release)
}
