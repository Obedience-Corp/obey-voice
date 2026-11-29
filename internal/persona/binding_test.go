package persona

import (
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func writeProfile(t *testing.T, id, name, promptRef string) {
	t.Helper()
	p := &Profile{
		Schema:      Schema,
		ID:          id,
		DisplayName: name,
		TTS:         TTS{Provider: "kokoro", Voice: "af_heart"},
		Prompts:     PromptRefs{Persona: promptRef},
	}
	if err := Write(p, false); err != nil {
		t.Fatal(err)
	}
}

func TestResolveBindingSnapshotsIdentity(t *testing.T) {
	setConfigDir(t, t.TempDir())
	writeProfile(t, "ada", "Ada", "ada-prompt")
	writeProfile(t, "bob", "Bob", "bob-prompt")
	cfg := &config.Config{ActivePersona: "ada", AgentName: "Samantha"}

	binding, err := ResolveBinding(cfg, "")
	if err != nil {
		t.Fatalf("ResolveBinding() error = %v", err)
	}
	if binding.PersonaID != "ada" || binding.AgentName != "Ada" || binding.PromptRef != "ada-prompt" {
		t.Fatalf("binding = %+v, want ada identity", binding)
	}
	if binding.TTS.Voice != "af_heart" {
		t.Fatalf("binding TTS = %+v, want profile voice", binding.TTS)
	}
	// Resolving must not mutate the caller's config — Apply runs on the
	// snapshot only.
	if cfg.AgentName != "Samantha" {
		t.Fatalf("cfg.AgentName = %q, ResolveBinding mutated the caller's config", cfg.AgentName)
	}
}

func TestBindingIsolatedFromLaterPersonaEdits(t *testing.T) {
	setConfigDir(t, t.TempDir())
	writeProfile(t, "ada", "Ada", "ada-prompt")
	writeProfile(t, "bob", "Bob", "bob-prompt")
	cfg := &config.Config{ActivePersona: "ada"}

	binding, err := ResolveBinding(cfg, "")
	if err != nil {
		t.Fatalf("ResolveBinding() error = %v", err)
	}

	// Edit the bound persona on disk and switch the global active persona —
	// both happen while the session is "in flight".
	writeProfile(t, "ada", "Evil Ada", "evil-prompt")
	if err := Use(cfg, "bob"); err != nil {
		t.Fatalf("Use() error = %v", err)
	}

	if binding.AgentName != "Ada" || binding.PromptRef != "ada-prompt" {
		t.Fatalf("binding changed after disk edit/persona switch: %+v", binding)
	}
	bcfg := binding.Config()
	if bcfg.AgentName != "Ada" || bcfg.Persona != "ada-prompt" {
		t.Fatalf("binding config tracked live state: agent %q persona %q", bcfg.AgentName, bcfg.Persona)
	}

	// Use() still updated the default for the NEXT session.
	if cfg.ActivePersona != "bob" {
		t.Fatalf("ActivePersona = %q, want bob after Use", cfg.ActivePersona)
	}
	next, err := ResolveBinding(cfg, "")
	if err != nil {
		t.Fatalf("ResolveBinding() after Use error = %v", err)
	}
	if next.PersonaID != "bob" || next.AgentName != "Bob" {
		t.Fatalf("next binding = %+v, want bob identity", next)
	}
}

func TestResolveBindingExplicitIDOverridesActive(t *testing.T) {
	setConfigDir(t, t.TempDir())
	writeProfile(t, "ada", "Ada", "ada-prompt")
	writeProfile(t, "bob", "Bob", "bob-prompt")
	cfg := &config.Config{ActivePersona: "ada"}

	binding, err := ResolveBinding(cfg, "bob")
	if err != nil {
		t.Fatalf("ResolveBinding(bob) error = %v", err)
	}
	if binding.PersonaID != "bob" || binding.AgentName != "Bob" {
		t.Fatalf("binding = %+v, want bob identity", binding)
	}
	if cfg.ActivePersona != "ada" {
		t.Fatalf("explicit binding changed active persona to %q", cfg.ActivePersona)
	}
}

func TestBindingConfigReturnsIndependentCopies(t *testing.T) {
	setConfigDir(t, t.TempDir())
	writeProfile(t, "ada", "Ada", "ada-prompt")
	cfg := &config.Config{ActivePersona: "ada"}

	binding, err := ResolveBinding(cfg, "")
	if err != nil {
		t.Fatalf("ResolveBinding() error = %v", err)
	}
	c1 := binding.Config()
	c1.AgentName = "Mutated"
	if got := binding.Config().AgentName; got != "Ada" {
		t.Fatalf("binding snapshot mutated through Config() copy: %q", got)
	}
}

func TestResolveBindingUnknownID(t *testing.T) {
	setConfigDir(t, t.TempDir())
	cfg := &config.Config{}
	if _, err := ResolveBinding(cfg, "ghost"); err == nil {
		t.Fatal("ResolveBinding(ghost) = nil error, want not-found")
	}
	if _, err := ResolveBinding(nil, "ada"); err == nil {
		t.Fatal("ResolveBinding(nil cfg) = nil error, want error")
	}
}

func TestResolveBindingCarriesPersonaBrain(t *testing.T) {
	setConfigDir(t, t.TempDir())
	p := &Profile{
		Schema: Schema, ID: "research", DisplayName: "Research",
		Brain:   Brain{Provider: "ollama", Model: "qwen2.5:14b"},
		TTS:     TTS{Provider: "kokoro", Voice: "af_heart"},
		Prompts: PromptRefs{Persona: "research"},
	}
	if err := Write(p, false); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{BrainProvider: "claude", OllamaModel: "llama3"}

	binding, err := ResolveBinding(cfg, "research")
	if err != nil {
		t.Fatalf("ResolveBinding() error = %v", err)
	}
	if binding.BrainProvider != "ollama" || binding.BrainModel != "qwen2.5:14b" {
		t.Fatalf("binding brain = %s/%s, want ollama/qwen2.5:14b", binding.BrainProvider, binding.BrainModel)
	}
	bcfg := binding.Config()
	if bcfg.BrainProvider != "ollama" || bcfg.OllamaModel != "qwen2.5:14b" {
		t.Fatalf("binding config = %s/%s, want persona routing for the runtime build", bcfg.BrainProvider, bcfg.OllamaModel)
	}
	// The caller's config keeps the app defaults.
	if cfg.BrainProvider != "claude" || cfg.OllamaModel != "llama3" {
		t.Fatalf("caller config mutated: %s/%s", cfg.BrainProvider, cfg.OllamaModel)
	}
}

func TestResolveDefaultsBindingUsesCompleteObeyProfile(t *testing.T) {
	setConfigDir(t, t.TempDir())
	p := &Profile{
		Schema:      Schema,
		ID:          DefaultID(),
		DisplayName: "Obey",
		Brain:       Brain{Provider: "ollama", Model: "llama3", Worker: Worker{Provider: "codex", Model: "gpt-6-sol"}},
		TTS:         TTS{Provider: "kokoro", Voice: "af_bella"},
		Prompts:     PromptRefs{Persona: DefaultID()},
	}
	if err := Write(p, false); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		BrainProvider: "grok",
		GrokModel:     "grok-build",
		TTSProvider:   "qwen3-tts",
		QwenTTSVoice:  "Vivian",
		AgentName:     "FromSettings",
	}

	binding, err := ResolveDefaultsBinding(cfg)
	if err != nil {
		t.Fatalf("ResolveDefaultsBinding() error = %v", err)
	}
	if binding.PersonaID != DefaultID() || binding.AgentName != "Obey" || binding.PromptRef != DefaultID() {
		t.Fatalf("defaults identity = %+v, want shipped name and prompt", binding)
	}
	if binding.TTS != p.TTS {
		t.Fatalf("defaults TTS = %+v, want saved profile %+v", binding.TTS, p.TTS)
	}
	bcfg := binding.Config()
	if bcfg.BrainProvider != "ollama" || bcfg.OllamaModel != "llama3" {
		t.Fatalf("defaults brain = %s/%s, want saved Obey model", bcfg.BrainProvider, bcfg.OllamaModel)
	}
	if bcfg.VoiceWorkerProvider != "codex" || bcfg.VoiceWorkerModel != "gpt-6-sol" {
		t.Fatalf("defaults lost Obey worker: %s/%s", bcfg.VoiceWorkerProvider, bcfg.VoiceWorkerModel)
	}
	if bcfg.TTSProvider != "kokoro" || bcfg.TTSVoice != "af_bella" {
		t.Fatalf("defaults TTS config = %s/%s, want saved Obey voice", bcfg.TTSProvider, bcfg.TTSVoice)
	}
	if cfg.TTSProvider != "qwen3-tts" || cfg.BrainProvider != "grok" {
		t.Fatalf("caller config mutated: %s/%s", cfg.TTSProvider, cfg.BrainProvider)
	}

	stolen, err := ResolveBinding(cfg, DefaultID())
	if err != nil {
		t.Fatalf("ResolveBinding(%s): %v", DefaultID(), err)
	}
	if stolen.Config().TTSProvider != "kokoro" {
		t.Fatal("control: ResolveBinding must still apply the default persona TTS")
	}
}

func TestResolveDefaultsBindingNilConfig(t *testing.T) {
	if _, err := ResolveDefaultsBinding(nil); err == nil {
		t.Fatal("ResolveDefaultsBinding(nil) = nil error, want error")
	}
}
