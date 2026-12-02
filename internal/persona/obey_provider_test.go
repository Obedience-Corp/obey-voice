package persona

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func TestApplyRoutesTheObeyDaemonProviderOnlyForAnObeyBrain(t *testing.T) {
	p := &Profile{ID: "router", Brain: Brain{Provider: "obey", ObeyProvider: "router", Model: "vendor/model-x"}}
	cfg := &config.Config{BrainProvider: "ollama", ObeyProvider: "app-daemon", ObeyModel: "app-model"}
	Apply(cfg, p)
	if cfg.ObeyProvider != "router" || cfg.ObeyModel != "vendor/model-x" {
		t.Fatalf("obey persona routed to %q / %q", cfg.ObeyProvider, cfg.ObeyModel)
	}
	if keys := OverriddenKeys(&config.Config{BrainProvider: "ollama"}, p); !slices.Contains(keys, "obey_provider") {
		t.Fatalf("overridden keys %v miss obey_provider", keys)
	}

	// A daemon provider left on a persona that no longer runs on obey must not
	// move the app's obey route.
	stale := &Profile{ID: "moved", Brain: Brain{Provider: "ollama", ObeyProvider: "router", Model: "local-model"}}
	cfg = &config.Config{ObeyProvider: "app-daemon"}
	Apply(cfg, stale)
	if cfg.ObeyProvider != "app-daemon" {
		t.Fatalf("non-obey persona changed obey_provider to %q", cfg.ObeyProvider)
	}
	if keys := OverriddenKeys(&config.Config{}, stale); slices.Contains(keys, "obey_provider") {
		t.Fatalf("non-obey persona claims obey_provider: %v", keys)
	}
}

func TestUpdateStackSavesTheObeyDaemonProvider(t *testing.T) {
	setConfigDir(t, t.TempDir())
	if err := Write(&Profile{Schema: Schema, ID: "robin", DisplayName: "Robin",
		TTS: TTS{Provider: "kokoro", Voice: "af_heart"}, Prompts: PromptRefs{Persona: "robin"}}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateStack("robin", Brain{Provider: "obey", ObeyProvider: " router ", Model: "vendor/model-x"}, TTS{Provider: "kokoro", Voice: "af_heart"}); err != nil {
		t.Fatal(err)
	}
	p, err := Load("robin")
	if err != nil {
		t.Fatal(err)
	}
	if p.Brain.ObeyProvider != "router" || p.Brain.Model != "vendor/model-x" {
		t.Fatalf("brain = %+v", p.Brain)
	}
	data, err := os.ReadFile(p.Path)
	if err != nil || !strings.Contains(string(data), "obey_provider: router") {
		t.Fatalf("persona.yaml = %s (%v)", data, err)
	}
}
