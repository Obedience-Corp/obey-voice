package personaruntime

import (
	"context"
	"errors"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/admission"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
)

// A timer's prompt is answered by the persona that set it, whatever names
// the prompt's text holds, without asking the classifier.
func TestTimerPromptIsAnsweredByThePersonaThatSetIt(t *testing.T) {
	f := newSelectorTestFixture(t, testProfile("jarvis", "Jarvis", "jarvis"), testProfile("santa", "Santa", "samantha"))
	defer f.close(t)
	f.selector.opts.AddressResolver = addressResolverFunc(func(context.Context, brain.AddressRequest) (brain.Addressee, error) {
		t.Error("a timer prompt invoked the classifier")
		return brain.Addressee{}, errors.New("offline")
	})
	ctx := admission.WithPersona(t.Context(), "santa")
	got, err := f.selector.Route(ctx, "Scheduled request, now due: ask Jarvis for the weather", false)
	if err != nil || got.Envelope.PersonaID != "santa" || got.Request != "Scheduled request, now due: ask Jarvis for the weather" || got.LocalReply != "" {
		t.Fatalf("admission=%+v err=%v", got, err)
	}
}

// A persona that is gone leaves the prompt with the selected persona.
func TestTimerPromptForAMissingPersonaGoesToTheSelectedOne(t *testing.T) {
	f := newSelectorTestFixture(t, testProfile("jarvis", "Jarvis", "jarvis"), testProfile("santa", "Santa", "samantha"))
	defer f.close(t)
	before := f.selector.Snapshot().PersonaID
	got, err := f.selector.Route(admission.WithPersona(t.Context(), "missing"), "Scheduled request, now due: draw a cat", false)
	if err != nil || got.Envelope.PersonaID != before {
		t.Fatalf("admission=%+v err=%v, want %s", got, err, before)
	}
}
