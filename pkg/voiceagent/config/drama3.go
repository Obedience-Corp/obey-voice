package config

import (
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audiocpp"
)

// Drama3ProviderName is the tts_provider value for Fish Audio's Drama 3.
const Drama3ProviderName = "drama-3"

// Drama3VoicesSubdir is where registered Drama 3 voices live under models_dir.
const Drama3VoicesSubdir = "drama-3-voices"

// Drama3Keep is how long Drama 3 stays loaded after a conversation.
func Drama3Keep(cfg *Config) time.Duration {
	return time.Duration(max(0, cfg.Drama3KeepMinutes)) * time.Minute
}

// Drama3VoicesDir is the registered-voice store under modelsDir.
func Drama3VoicesDir(modelsDir string) string { return filepath.Join(modelsDir, Drama3VoicesSubdir) }

// RenderTTSProviders is every engine --tts-provider accepts on a batch render.
func RenderTTSProviders() []string { return ttsProviderEnum() }

// Drama3RegisteredVoiceNames lists the saved voices, sorted, without loading a
// model.
func Drama3RegisteredVoiceNames(modelsDir string) []string {
	entries, err := os.ReadDir(Drama3VoicesDir(modelsDir))
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		canonical, err := CanonicalAudio8VoiceName(entry.Name())
		if !entry.IsDir() || err != nil || canonical != entry.Name() {
			continue
		}
		if _, err := os.Stat(filepath.Join(Drama3VoicesDir(modelsDir), entry.Name(), "voice.json")); err == nil {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return names
}

// Drama3Missing names the part that is not installed, or "" when both are.
func Drama3Missing(modelsDir string) string {
	if _, err := os.Stat(filepath.Join(modelsDir, audiocpp.EngineSubdir, "bin", "audiocpp_server")); err != nil {
		return "engine"
	}
	if _, err := os.Stat(filepath.Join(modelsDir, audiocpp.Drama3Subdir, audiocpp.Drama3File)); err != nil {
		return "model"
	}
	return ""
}

func drama3Diagnostic(cfg *Config, modelsDir string) Diagnostic {
	d := Diagnostic{Name: "tts-provider", Severity: SeverityError}
	voices := Drama3RegisteredVoiceNames(modelsDir)
	switch missing, voice := Drama3Missing(modelsDir), TTSVoiceFor(cfg, Drama3ProviderName); {
	case missing != "":
		d.Detail = "drama-3 is selected but its " + missing + " is not installed under " + modelsDir
		d.Remediation = "run `obey-voice models ensure --drama-3`"
	case voice == "":
		d.Detail = "drama-3 is selected but no voice is chosen"
		d.Remediation = "register one with `obey-voice voices register NAME --provider drama-3`, then choose it for the persona or set drama3_voice"
	case !slices.Contains(voices, voice):
		d.Detail = "drama-3 has no registered voice named " + voice
		d.Remediation = "list them with `obey-voice voices registered --provider drama-3`"
	default:
		d.Severity = SeverityOK
		d.Detail = "drama-3 (voice " + voice + ")"
	}
	return d
}
