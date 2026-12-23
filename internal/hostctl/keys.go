package hostctl

import (
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// KeysNoteFor is KeysNote, and for a program that no shell started, which has
// no keys to compare, what may be missing by what is set up on this computer.
// It is empty when nothing here uses a key.
func KeysNoteFor(keys []string, cfg *config.Config, profiles []*persona.Profile) string {
	if len(keys) > 0 {
		return KeysNote(keys)
	}
	var saved, programs []string
	if cfg.DecisionEnabled && (cfg.DecisionProvider == "jev" || cfg.DecisionProvider == "openai") && cfg.DecisionAPIKey == "" {
		saved = append(saved, "the decision model")
	}
	speech := cfg.TTSProvider == "openai-speech"
	program := func(provider string) {
		for _, spec := range config.RegisteredBrainProviders() {
			if spec.Name == provider && spec.CLIBinary != "" && !slices.Contains(programs, spec.Description) {
				programs = append(programs, spec.Description)
			}
		}
	}
	program(cfg.BrainProvider)
	for _, p := range profiles {
		if !p.Inactive {
			program(p.Brain.Provider)
			speech = speech || p.TTS.Provider == "openai-speech"
		}
	}
	if speech && !thisComputer(config.OpenAISpeechURL(cfg)) && cfg.OpenAISpeechAPIKey == os.Getenv("OPENAI_SPEECH_API_KEY") {
		saved = append(saved, "the speech server")
	}
	if len(saved)+len(programs) == 0 {
		return ""
	}
	note := "Conversations from your devices run in the background and do not see API keys that are set only in a terminal."
	if len(saved) > 0 {
		note += " Save the key for " + strings.Join(saved, " and ") + " in Settings."
	}
	if len(programs) > 0 {
		note += " If " + strings.Join(programs, " or ") + " uses one, sign in to it on this computer instead."
	}
	return note
}

func thisComputer(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return u.Hostname() == "localhost" || err == nil && ip.IsLoopback()
}
