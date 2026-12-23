package persona

import (
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func TestWindowsPersonasDoNotNeedPhonon(t *testing.T) {
	for _, p := range shippedProfiles() {
		linux := *p
		linux.TTS.Provider, linux.TTS.Voice = config.OpenAISpeechProviderName, "Zoey"
		windows := linux
		useVoiceFor("linux", &linux)
		if linux.TTS.Provider != config.OpenAISpeechProviderName || linux.TTS.Voice != "Zoey" {
			t.Errorf("%s changed off Windows: %+v", p.ID, linux.TTS)
		}
		useVoiceFor("windows", &windows)
		if _, listed := windowsVoices[p.ID]; listed && windows.TTS.Provider != "kokoro" {
			t.Errorf("%s = %+v", p.ID, windows.TTS)
		}
		useVoiceFor("windows", p)
		if p.TTS.Provider == config.OpenAISpeechProviderName {
			t.Errorf("%s still needs Phonon on Windows", p.ID)
		}
	}
}
