package pipeline

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ollama/ollama/api"

	admissionpolicy "github.com/Obedience-Corp/obey-voice/pkg/voiceagent/admission"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// promptHarness is a timer harness whose persona is "nova", recording which
// persona each admission was asked for and every user line shown.
type promptHarness struct {
	*timerHarness
	mu     sync.Mutex
	asked  []string
	inputs []events.UserInput
}

func newPromptHarness(t *testing.T) *promptHarness {
	h := &promptHarness{timerHarness: newTimerHarness(t)}
	h.p.AdmitInput = func(ctx context.Context, input string, _ bool) (ResponseAdmission, error) {
		h.mu.Lock()
		h.asked = append(h.asked, admissionpolicy.Persona(ctx))
		h.mu.Unlock()
		return ResponseAdmission{Request: input, Envelope: events.ResponseEnvelope{PersonaID: "nova", DisplayName: "Nova"}}, nil
	}
	events.Subscribe(h.p.Events, func(e events.UserInput) {
		h.mu.Lock()
		h.inputs = append(h.inputs, e)
		h.mu.Unlock()
	})
	return h
}

func (h *promptHarness) setCatTimer() {
	h.t.Helper()
	r := h.turn(false, "In a minute, draw me a cat.", replies(batch(timerToolCall("action", "set", "in", "1m", "prompt", "draw a cat"))))
	if r.err != nil {
		h.t.Fatal(r.err)
	}
	if want := []string{"Scheduled in 1 minute: draw a cat."}; !slices.Equal(r.spoken, want) {
		h.t.Fatalf("spoken = %q, want %q", r.spoken, want)
	}
	n := len(r.added)
	if n < 2 || !strings.Contains(r.added[n-2].Content, "do not carry it out now") {
		h.t.Fatalf("saved %+v, want a result telling the model to wait", r.added)
	}
}

// runBackground runs the host's idle turn with script answering it, and
// returns the tools its request offered and the newest request's messages.
func (h *promptHarness) runBackground(script func(string) []api.ChatResponse) ([][]string, []api.Message) {
	h.t.Helper()
	h.personaControlHarness.mu.Lock()
	h.chats, h.tools, h.script = 0, nil, script
	h.personaControlHarness.mu.Unlock()
	if err := h.p.RunBackgroundTurn(context.Background()); err != nil {
		h.t.Fatal(err)
	}
	h.personaControlHarness.mu.Lock()
	defer h.personaControlHarness.mu.Unlock()
	return slices.Clone(h.tools), slices.Clone(h.lastRequest.Messages)
}

func TestPromptTimerRunsItsPromptForThePersonaThatSetIt(t *testing.T) {
	h := newPromptHarness(t)
	h.p.StartTimers()
	h.setCatTimer()
	list := h.p.Timers.List()
	if len(list) != 1 || list[0].Prompt != "draw a cat" || list[0].Persona != "nova" {
		t.Fatalf("timers = %+v, want the prompt and its persona kept", list)
	}

	h.clock.jump(time.Minute)
	fired := h.firedEvents()
	if len(fired) != 1 || fired[0].Prompt != "draw a cat" || fired[0].Message != "Scheduled prompt: draw a cat." {
		t.Fatalf("fired = %+v", fired)
	}
	if !h.p.BackgroundPending() {
		t.Fatal("the due prompt is not pending at the next idle point")
	}
	spoke := len(h.tts.Calls())
	tools, sent := h.runBackground(replies([]api.ChatResponse{{Message: api.Message{Role: "assistant", Content: "Here is your cat."}, Done: true, DoneReason: "stop"}}))

	if len(tools) == 0 || slices.Contains(tools[0], "timer") {
		t.Fatalf("tools = %q, want a turn with tools but no timer tool", tools)
	}
	last := sent[len(sent)-1]
	if last.Role != "user" || !strings.Contains(last.Content, "Scheduled request, now due: draw a cat") {
		t.Fatalf("request ends with %s %q", last.Role, last.Content)
	}
	h.mu.Lock()
	asked, inputs := slices.Clone(h.asked), slices.Clone(h.inputs)
	h.mu.Unlock()
	if asked[len(asked)-1] != "nova" {
		t.Fatalf("admission was asked for %q, want nova", asked)
	}
	shown := inputs[len(inputs)-1]
	if shown.Text != "draw a cat" || shown.Scheduled != "Scheduled" {
		t.Fatalf("user line = %+v, want the prompt shown as scheduled", shown)
	}
	if spoken := h.tts.Calls()[spoke:]; !slices.Contains(spoken, "Here is your cat.") || slices.Contains(spoken, "Scheduled prompt: draw a cat.") {
		t.Fatalf("spoken = %q, want the reply and no announcement", spoken)
	}
	if h.p.BackgroundPending() {
		t.Fatal("the prompt is still pending after it ran")
	}
}

// A prompt that fires late, as after the app was closed or the computer
// slept, runs once, labelled with when it was due.
func TestLatePromptTimerSaysWhenItWasDue(t *testing.T) {
	h := newPromptHarness(t)
	h.setCatTimer()
	// The turn started the timers; an hour passes before the next wake.
	h.clock.jump(time.Hour)
	if fired := h.firedEvents(); len(fired) != 1 || fired[0].Message != "Scheduled prompt from 4:01 PM: draw a cat." {
		t.Fatalf("fired = %+v", fired)
	}
	h.runBackground(replies([]api.ChatResponse{{Message: api.Message{Role: "assistant", Content: "Cat."}, Done: true, DoneReason: "stop"}}))
	h.mu.Lock()
	shown := h.inputs[len(h.inputs)-1]
	h.mu.Unlock()
	if shown.Scheduled != "Scheduled · due 4:01 PM" {
		t.Fatalf("user line = %+v", shown)
	}
	if h.p.BackgroundPending() {
		t.Fatal("the late prompt would run twice")
	}
}

// A person's own turn still shows as theirs and asks admission for no
// particular persona.
func TestTypedTurnIsNotScheduled(t *testing.T) {
	h := newPromptHarness(t)
	h.turn(false, "Hello.", replies([]api.ChatResponse{{Message: api.Message{Role: "assistant", Content: "Hi."}, Done: true, DoneReason: "stop"}}))
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.asked[0] != "" || h.inputs[0].Scheduled != "" || h.inputs[0].Text != "Hello." {
		t.Fatalf("asked %q, shown %+v", h.asked, h.inputs)
	}
}
