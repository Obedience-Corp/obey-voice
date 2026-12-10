package personaruntime

import (
	"path/filepath"
	"testing"

	"github.com/Obedience-Corp/obey-go-sdk/pkg/obey"
	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
)

// A persona on an Obey profile that Obey reports on device is not hosted, so
// it gets no hosted notice or tag; on any other Obey profile it still is.
func TestObeyPersonaOnALocalProfileIsNotHosted(t *testing.T) {
	t.Cleanup(func() { brain.RecordObeyProviders(nil) })
	on := true
	brain.RecordObeyProviders([]obey.ProviderInfo{{ID: "qwen-local", OnDevice: &on}, {ID: "claude-code"}})
	for _, c := range []struct {
		profile string
		hosted  bool
	}{{"qwen-local", false}, {"claude-code", true}, {"unknown", true}} {
		root := t.TempDir()
		catalog := persona.Catalog{Dir: filepath.Join(root, "personas")}
		promptDir := filepath.Join(root, "prompts")
		profile := testProfile("nora", "Nora", "nora")
		profile.Brain.Provider, profile.Brain.ObeyProvider = "obey", c.profile
		writeTestProfile(t, catalog.Dir, profile)
		writeTestPrompt(t, promptDir, "nora", "You are {agent_name}.")
		base := &config.Config{ActivePersona: "nora", BrainProvider: "obey", ObeyProvider: c.profile, ObeyModel: "m", PromptsDir: promptDir, WorkDir: root, MaxHistory: 20}
		binding, err := catalog.ResolveBinding(base, "nora")
		if err != nil {
			t.Fatal(err)
		}
		hash, err := brain.PersonaPromptHash(binding.Config())
		if err != nil {
			t.Fatal(err)
		}
		provider := newSelectorTestBrain(hash, nil)
		p := &pipeline.Pipeline{Brain: provider, Events: events.NewBus()}
		selector, err := NewSelector(SelectionOptions{Base: base, Catalog: catalog, Pipeline: p, SessionID: "s", Initial: binding,
			Persist: func([]brain.Turn, events.PersonaSelection) error { return nil }})
		if err != nil {
			t.Fatal(err)
		}
		if got := selector.Snapshot().Hosted; got != c.hosted {
			t.Errorf("obey profile %q: hosted = %v, want %v", c.profile, got, c.hosted)
		}
		if _, notice := selector.HostedNotice(events.ResponseEnvelope{Hosted: selector.Snapshot().Hosted, BrainProvider: "obey", DisplayName: "Nora", PersonaID: "nora"}); notice != c.hosted {
			t.Errorf("obey profile %q: notice = %v, want %v", c.profile, notice, c.hosted)
		}
		_ = p.CloseBrains()
	}
}
