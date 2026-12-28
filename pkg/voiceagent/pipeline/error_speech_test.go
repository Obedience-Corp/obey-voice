package pipeline

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/job"
)

func TestProviderErrorsDoNotSynthesizeOrPlaySpeech(t *testing.T) {
	for _, textMode := range []bool{false, true} {
		for _, recovered := range []bool{false, true} {
			bus := events.NewBus()
			tts := &fakeTTS{}
			player := newFakePlayer(time.Millisecond)
			var reports []events.Error
			events.Subscribe(bus, func(e events.Error) { reports = append(reports, e) })
			p := &Pipeline{STT: &fakeSTT{text: "hello"}, Brain: &fakeBrain{streamErr: errors.New("provider unavailable"), recovered: recovered}, TTS: tts, Player: player, Events: bus}
			var err error
			if textMode {
				err = p.RunTurnTextMode(t.Context(), "hello")
			} else {
				_, err = p.RunTurn(t.Context())
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(tts.CallTimes()) != 0 || len(player.FinishedTimes()) != 0 {
				t.Fatal("provider failure generated audio")
			}
			if len(reports) != 1 || !strings.Contains(reports[0].Message, "provider unavailable") {
				t.Fatalf("failure details=%v", reports)
			}
			_ = player.Close()
		}
	}
}

func TestNarrationErrorsStayTextOnly(t *testing.T) {
	for _, which := range []string{"source failure", "empty source", "job failure", "empty job result"} {
		t.Run(which, func(t *testing.T) {
			bus := events.NewBus()
			tts := &fakeTTS{}
			player := newFakePlayer(time.Millisecond)
			defer player.Close()
			var reports []events.Error
			events.Subscribe(bus, func(e events.Error) { reports = append(reports, e) })
			p := &Pipeline{Events: bus, TTS: tts, Player: player}
			n := &Narrator{pipeline: p}
			switch which {
			case "source failure", "empty source":
				n.planSource = func(context.Context, string) ([]narrateUnit, error) {
					if which == "source failure" {
						return nil, errors.New("permission denied")
					}
					return nil, nil
				}
				n.startPlayback(t.Context(), "fixture")
			case "job failure":
				n.storyJobID = "fixture"
				n.handleJobDone("fixture", job.StateFailed, "", errors.New("worker unavailable"))
			case "empty job result":
				n.storyJobID = "fixture"
				n.handleJobDone("fixture", job.StateDone, "", nil)
			}
			if len(reports) != 1 || reports[0].Message == "" || len(tts.CallTimes()) != 0 {
				t.Fatalf("reports=%v synthesis=%v", reports, tts.CallTimes())
			}
		})
	}
}

// A failed job is said once, briefly and after the turn in flight, while its
// row keeps the full error.
func TestWorkerFailureIsSpokenOnceAfterTheTurn(t *testing.T) {
	detail := "provider request failed: " + strings.Repeat("context ", 30) + "authentication expired"
	for name, tc := range map[string]struct {
		err  error
		line string
	}{
		"failed":      {errors.New(detail), "A job failed."},
		"out of time": {fmt.Errorf("fixture: %w", brain.ErrWorkerOutOfTime), "A job ran out of time."},
	} {
		t.Run(name, func(t *testing.T) {
			bus := events.NewBus()
			tts := &fakeTTS{}
			player := newFakePlayer(time.Millisecond)
			defer player.Close()
			jobs := job.NewTable(t.Context())
			defer jobs.Close()
			p := &Pipeline{Events: bus, TTS: tts, Player: player}
			a := NewAgency(p, jobs, nil, &config.Config{}, nil)
			p.Agency = a
			var report events.JobFailed
			events.Subscribe(bus, func(e events.JobFailed) { report = e })

			p.incActiveTurn()
			a.onJobDone("fixture", job.StateFailed, "", tc.err)
			a.tryFlushPending()
			if report.Err != tc.err.Error() || len(tts.Texts()) != 0 {
				t.Fatalf("during a turn: report=%+v speech=%q", report, tts.Texts())
			}
			p.decActiveTurn()
			a.tryFlushPending()
			if got := tts.Texts(); len(got) != 1 || got[0] != tc.line {
				t.Fatalf("speech = %q, want %q once", got, tc.line)
			}
		})
	}
}

// The failure, with its reason, is in the record the persona's next turn is
// sent, so "did it finish?" is answered from it.
func TestWorkerFailureReachesThePersonasNextTurn(t *testing.T) {
	h := newPersonaControlHarness(t)
	detail := "provider request failed: authentication expired"
	h.worker.err = errors.New(detail)
	h.a.ReplaceWorker(h.worker, h.cfg.Clone(), nil)
	failed := make(chan events.JobFailed, 1)
	events.Subscribe(h.p.Events, func(e events.JobFailed) { failed <- e })
	id := h.spawn("Tidy the fixture notes")
	select {
	case e := <-failed:
		if e.ID != id || e.Err != detail {
			t.Fatalf("report = %+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no failure reported")
	}
	line := "The job for Tidy the fixture notes failed."
	deadline := time.After(3 * time.Second)
	for !slices.Contains(h.tts.Calls(), line) {
		select {
		case <-deadline:
			t.Fatalf("speech = %q", h.tts.Calls())
		case <-time.After(5 * time.Millisecond):
			// The job may have failed while "I'll work on that" was still
			// playing. It is then said at the next idle point: the end of the
			// turn, which this harness does not run.
			h.a.AfterTurn()
		}
	}
	for _, spoken := range h.tts.Calls() {
		if strings.Contains(spoken, "authentication") {
			t.Fatalf("the error was spoken: %q", spoken)
		}
	}

	h.turn(false, "Did it finish?", nil)
	h.mu.Lock()
	req := h.lastRequest
	h.mu.Unlock()
	found := false
	for _, m := range req.Messages {
		if m.Role == "assistant" && strings.Contains(m.Content, line) && strings.Contains(m.Content, detail) {
			found = true
		}
	}
	if !found {
		t.Fatalf("the next turn was not told of the failure: %+v", req.Messages)
	}
	if n := slices.Index(h.tts.Calls(), line); slices.Contains(h.tts.Calls()[n+1:], line) {
		t.Fatalf("the failure was spoken twice: %q", h.tts.Calls())
	}
}
