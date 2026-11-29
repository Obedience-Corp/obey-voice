//go:build !integration

package cmd

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/namegate"
	"github.com/Obedience-Corp/obey-voice/internal/persona"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
)

const notForAnyone = "what's for dinner tonight?"

func headlessRuntime(cfg *config.Config, selector bool) *appTUI.ConversationRuntime {
	rt := &appTUI.ConversationRuntime{Pipeline: &pipeline.Pipeline{}, Bus: events.NewBus(), SessionCfg: cfg, AgentName: "Nora"}
	if selector {
		rt.Pipeline.AdmitInput = func(context.Context, string, bool) (pipeline.ResponseAdmission, error) {
			return pipeline.ResponseAdmission{}, nil
		}
	}
	return rt
}

// A product's assistant with no window open: asleep until its name, in the
// conversation while one is going, asleep again after quiet. This is the same
// behaviour the terminal app has, from the same package.
func TestConversationWithNoInterfaceAnswersToItsName(t *testing.T) {
	const window = 600 * time.Millisecond
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora", StayAwake: window})
	orig := namegate.ListCast
	namegate.ListCast = func() ([]*persona.Profile, error) {
		return []*persona.Profile{{ID: "nora", DisplayName: "Nora", Aliases: []string{"Norah"}}}, nil
	}
	t.Cleanup(func() { namegate.ListCast = orig })

	rt := headlessRuntime(&config.Config{NameSummonEnabled: true, VoiceFrontend: config.VoiceFrontendNLMS}, true)
	var said bytes.Buffer
	stop := installNameGate(rt, &said)
	gate := rt.Pipeline.AddressGate
	if gate == nil {
		t.Fatal("no gate: with no interface the assistant answers everything it hears")
	}
	if !strings.Contains(said.String(), "Answers to: norah, nora") && !strings.Contains(said.String(), "Answers to: nora, norah") {
		t.Errorf("it did not say what it answers to: %q", said.String())
	}
	if !strings.Contains(said.String(), "Say the name to wake it") {
		t.Errorf("it did not say the name is a wake word: %q", said.String())
	}

	if gate(notForAnyone) == "" {
		t.Fatal("asleep, it answered speech without its name")
	}
	if reason := gate("Norah, what time is it?"); reason != "" {
		t.Fatalf("its name with a request was vetoed: %s", reason)
	}
	rt.Bus.Emit(events.ThinkingStarted{})
	rt.Bus.Emit(events.SpeakingComplete{})
	if reason := gate(notForAnyone); reason != "" {
		t.Fatalf("right after a reply, a follow-up needed the name: %s", reason)
	}
	time.Sleep(window + 150*time.Millisecond)
	if gate(notForAnyone) == "" {
		t.Fatal("after quiet, it still answered speech without its name")
	}

	stop()
	rt.Bus.Emit(events.SpeakingComplete{})
	if gate(notForAnyone) == "" {
		t.Fatal("the gate kept following the conversation after it ended")
	}
}

// Obey Voice's own conversation with no interface is as it was.
func TestObeyVoiceWithNoInterfaceIsUnchanged(t *testing.T) {
	var said bytes.Buffer
	// Name summon off: nothing.
	rt := headlessRuntime(&config.Config{VoiceFrontend: config.VoiceFrontendNLMS}, true)
	installNameGate(rt, &said)()
	// Name summon on with persona selection: the selector routes, no gate.
	selected := headlessRuntime(&config.Config{NameSummonEnabled: true, VoiceFrontend: config.VoiceFrontendNLMS}, true)
	installNameGate(selected, &said)()
	if rt.Pipeline.AddressGate != nil || selected.Pipeline.AddressGate != nil || said.Len() != 0 {
		t.Fatalf("a gate or a message appeared: %q", said.String())
	}
	// No echo cancellation: refused, and it says why.
	risky := headlessRuntime(&config.Config{NameSummonEnabled: true, VoiceFrontend: config.VoiceFrontendOff}, false)
	installNameGate(risky, &said)()
	if risky.Pipeline.AddressGate != nil || !strings.Contains(said.String(), "voice front end is off") {
		t.Fatalf("gate=%v said=%q", risky.Pipeline.AddressGate != nil, said.String())
	}
	// No selector: the documented gate, name every time.
	said.Reset()
	plain := headlessRuntime(&config.Config{NameSummonEnabled: true, VoiceFrontend: config.VoiceFrontendNLMS}, false)
	installNameGate(plain, &said)()
	if plain.Pipeline.AddressGate == nil || plain.Pipeline.AddressGate(notForAnyone) == "" || strings.Contains(said.String(), "wake") {
		t.Fatalf("the plain gate: installed=%v said=%q", plain.Pipeline.AddressGate != nil, said.String())
	}
}
