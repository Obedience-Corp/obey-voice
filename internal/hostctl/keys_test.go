package hostctl

import (
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func init() {
	config.RegisterBrainProvider(config.BrainProviderSpec{Name: "codex", Description: "Codex CLI", CLIBinary: "codex"})
}

func TestKeysOnlyATerminalHasAreNamedWhenTheyMatter(t *testing.T) {
	t.Setenv("OPENAI_SPEECH_API_KEY", "terminal-only")
	program := &persona.Profile{Brain: persona.Brain{Provider: "codex"}}
	off := &persona.Profile{Brain: persona.Brain{Provider: "codex"}, Inactive: true}
	speech := config.Config{BrainProvider: "ollama", TTSProvider: "openai-speech", OpenAISpeechURL: "https://speech.example/v1", OpenAISpeechAPIKey: "terminal-only"}
	saved, here := speech, speech
	saved.OpenAISpeechAPIKey, here.OpenAISpeechURL = "saved", "http://localhost:11434/v1"
	for name, one := range map[string]struct {
		cfg      config.Config
		profiles []*persona.Profile
		want     string
	}{
		"local":            {config.Config{BrainProvider: "ollama"}, []*persona.Profile{off}, ""},
		"program":          {config.Config{BrainProvider: "ollama"}, []*persona.Profile{program}, "If Codex CLI uses one, sign in"},
		"decision":         {config.Config{DecisionEnabled: true, DecisionProvider: "openai"}, nil, "key for the decision model in Settings"},
		"decision saved":   {config.Config{DecisionEnabled: true, DecisionProvider: "openai", DecisionAPIKey: "k"}, nil, ""},
		"speech":           {speech, nil, "key for the speech server in Settings"},
		"speech, saved":    {saved, nil, ""},
		"speech, no cloud": {here, nil, ""},
	} {
		got := KeysNoteFor(nil, &one.cfg, one.profiles)
		if (one.want == "") != (got == "") || !strings.Contains(got, one.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
	// Names that are known say more than a guess.
	if got := KeysNoteFor([]string{"EXAMPLE_API_KEY"}, &speech, nil); got != KeysNote([]string{"EXAMPLE_API_KEY"}) {
		t.Errorf("by name: %q", got)
	}
}
