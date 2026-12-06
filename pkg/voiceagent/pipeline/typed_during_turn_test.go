package pipeline

import (
	"context"
	"slices"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/job"
	"github.com/ollama/ollama/api"
)

func answer(text string) []api.ChatResponse {
	return []api.ChatResponse{{Message: api.Message{Role: "assistant", Content: text}, Done: true, DoneReason: "stop"}}
}

// A job phrase typed while a turn was running goes to the model, which
// decides what happens to the running work; it is not taken as the phrase.
func TestJobPhraseTypedDuringATurnGoesToTheModel(t *testing.T) {
	for _, phrase := range []string{"Cancel that.", "never mind", "status", "Retry"} {
		t.Run(phrase, func(t *testing.T) {
			h := newPersonaControlHarness(t)
			id := h.spawn("Download the release archive")
			r := h.turnCtx(WithTypedDuringTurn(t.Context()), false, phrase, replies(answer("Still downloading.")))
			if r.err != nil || r.chats != 1 || h.state(id) != job.StateRunning {
				t.Fatalf("err = %v, model requests = %d, job = %s", r.err, r.chats, h.state(id))
			}
			if !slices.Contains(r.tools[0], "job_control") {
				t.Fatalf("the persona was not offered control of its job: %v", r.tools[0])
			}
		})
	}
}

// No shortcut takes typed input during a turn: a spawn intent and every
// narration control go to the model too.
func TestEveryShortcutTypedDuringATurnGoesToTheModel(t *testing.T) {
	for _, tc := range []struct {
		line string
		kind RouteKind
	}{
		{"search the web for lighthouses", RouteSpawn},
		{"tell me a long story", RouteNarrate},
		{"that's enough", RouteNarrateStop},
		{"wait", RouteNarratePause},
		{"keep going", RouteNarrateResume},
		{"skip", RouteNarrateSkip},
	} {
		t.Run(tc.line, func(t *testing.T) {
			h := newPersonaControlHarness(t)
			h.p.NarrationActive = func() bool { return true }
			if kind, _, ok := h.p.classifyUserTurn(tc.line); !ok || kind != tc.kind || !routeKindSkipsBrain(kind) {
				t.Fatalf("between turns %q routes as %q, ok %v", tc.line, kind, ok)
			}
			r := h.turnCtx(WithTypedDuringTurn(t.Context()), false, tc.line, replies(answer("All right.")))
			if r.err != nil || r.chats != 1 {
				t.Fatalf("err = %v, model requests = %d", r.err, r.chats)
			}
		})
	}
}

// The model can act on the phrase: its cancel ends the job.
func TestCancelTypedDuringATurnIsCarriedOutByTheModel(t *testing.T) {
	h := newPersonaControlHarness(t)
	id := h.spawn("Download the release archive")
	r := h.turnCtx(WithTypedDuringTurn(t.Context()), false, "cancel", replies(batch(controlCall("cancel", id))))
	r.settled(t, 1, "", "Stopped.")
	if h.state(id) != job.StateAborted {
		t.Fatalf("job is %s", h.state(id))
	}
}

// Typed while nothing was running, the same phrase keeps its own path.
func TestJobPhraseTypedBetweenTurnsSkipsTheModel(t *testing.T) {
	h := newPersonaControlHarness(t)
	id := h.spawn("Download the release archive")
	r := h.turn(false, "Cancel that.", nil)
	if r.chats != 0 || h.state(id) != job.StateAborted {
		t.Fatalf("model requests = %d, job = %s", r.chats, h.state(id))
	}
}

// job_control is offered on every live turn while jobs can run, with or
// without a job of the persona's own, so the tools sent stay the same. A
// moved reply is listed as one, among the persona's own jobs.
func TestMovedReplyIsListedAsOneAndCanBeControlled(t *testing.T) {
	c := newMovingConversation(t)
	fresh := newWorkingBrain()
	t.Cleanup(fresh.end)
	admit := c.p.AdmitInput
	c.p.AdmitInput = func(ctx context.Context, input string, background bool) (ResponseAdmission, error) {
		if c.p.LiveBrainBusy() {
			if err := c.p.ReplaceConversationBrain(fresh, nil, &config.Config{AgentName: "Anika", ActivePersona: "anika"}, nil); err != nil {
				return ResponseAdmission{}, err
			}
		}
		return admit(ctx, input, background)
	}
	c.holdTurn()
	c.move()
	if err := c.p.RunTurnTextMode(t.Context(), "Anika, how is it going?"); err != nil {
		t.Fatal(err)
	}
	c.anika.mu.Lock()
	first := c.anika.opts[0]
	c.anika.mu.Unlock()
	fresh.mu.Lock()
	next := fresh.opts[len(fresh.opts)-1]
	fresh.mu.Unlock()
	if !first.JobControl || !next.JobControl {
		t.Fatalf("job_control offered: before any job %v, with the moved reply %v", first.JobControl, next.JobControl)
	}
	facts := next.WorkerFacts
	if len(facts) != 1 || !facts[0].Moved || !facts[0].Own {
		t.Fatalf("facts = %+v", facts)
	}
	if !slices.Contains(brain.ListedWorkerFactIDs(facts), facts[0].ID) {
		t.Fatalf("the moved reply is not listed: %+v", facts)
	}
	close(c.anika.release)
}

// With background workers off, job_control is not offered.
func TestJobControlIsNotOfferedWithWorkersOff(t *testing.T) {
	c := newMovingConversation(t)
	c.jobs.SetEnabled(false)
	if err := c.p.RunTurnTextMode(t.Context(), "Anika, hello."); err != nil {
		t.Fatal(err)
	}
	c.anika.mu.Lock()
	defer c.anika.mu.Unlock()
	if c.anika.opts[0].JobControl {
		t.Fatal("job_control offered with workers off")
	}
}
