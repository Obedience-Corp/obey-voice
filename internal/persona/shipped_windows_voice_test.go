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
		if _, listed := kokoroVoices[p.ID]; listed && windows.TTS.Provider != "kokoro" {
			t.Errorf("%s = %+v", p.ID, windows.TTS)
		}
		useVoiceFor("windows", p)
		if p.TTS.Provider == config.OpenAISpeechProviderName {
			t.Errorf("%s still needs Phonon on Windows", p.ID)
		}
	}
}

func TestUseKokoroVoiceKeepsTheRestOfThePersona(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	if err := SeedBuiltins(&config.Config{}); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateStack("jarvis", Brain{Provider: "claude", Model: "opus"}, TTS{Provider: config.OpenAISpeechProviderName, Voice: "Edwin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := UseKokoroVoice("jarvis"); err != nil {
		t.Fatal(err)
	}
	p, err := Load("jarvis")
	if err != nil {
		t.Fatal(err)
	}
	if p.TTS.Provider != "kokoro" || p.TTS.Voice != "bm_george" || p.Brain.Provider != "claude" || p.Brain.Model != "opus" {
		t.Fatalf("tts %+v, brain %+v", p.TTS, p.Brain)
	}
}
