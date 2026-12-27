//go:build !integration

package cmd

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func settingOf(t *testing.T, key string) (host.SettingsList, host.Setting) {
	t.Helper()
	all, err := listHostSettings()
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(all.Settings, func(s host.Setting) bool { return s.Key == key })
	if at < 0 {
		return all, host.Setting{}
	}
	return all, all.Settings[at]
}

func TestADeviceSeesSettingsAndNoSecrets(t *testing.T) {
	personaEnv(t)
	t.Setenv("TTS_LOOKAHEAD", "4")
	all, one := settingOf(t, "tts_lookahead")
	if !one.Fixed || one.Type != "int" || one.Title == "" || one.Help == "" || one.Min == nil {
		t.Errorf("%+v", one)
	}
	// The settings, and not what the active persona has over them.
	if all.Voice != (host.VoiceChoice{Provider: "kokoro", Voice: "af_heart"}) || all.Brain.Model == "qwen2.5:14b" || all.Worker != (host.BrainChoice{}) {
		t.Errorf("%+v", all)
	}
	for _, key := range []string{"tts_worker_token", "openai_speech_api_key", "remote_tools_enabled", "active_persona"} {
		if _, one := settingOf(t, key); one.Key != "" {
			t.Errorf("shown: %s", key)
		}
		wantHostRefusal(t, changeHostSettings(host.SettingsChange{Set: map[string]any{key: "x"}}), http.StatusBadRequest, "")
	}
	if _, one := settingOf(t, "tts_provider"); !slices.Contains(one.Options, host.SettingOption{Value: "drama-3", Title: "Drama 3"}) {
		t.Errorf("%+v", one.Options)
	}
}

func TestADeviceChangesSettings(t *testing.T) {
	dir := personaEnv(t)
	err := changeHostSettings(host.SettingsChange{
		// Numbers come out of JSON as floats.
		Set:    map[string]any{"tts_lookahead": 3.0, "speech_speed": 1.1, "voice_timers": false, "stt_custom_words": []any{"Kubernetes"}},
		Brain:  &host.BrainChoice{Provider: "obey", ObeyProvider: "fx", Model: "a/b"},
		Voice:  &host.VoiceChoice{Provider: "kokoro", Voice: "bm_george"},
		Worker: &host.BrainChoice{Provider: "claude", Model: "default"},
	})
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"tts_lookahead: 3\n", "speech_speed: 1.1", "voice_timers: false", "Kubernetes", "tts_voice: bm_george"} {
		if !strings.Contains(string(file), line) {
			t.Errorf("no %q in\n%s", line, file)
		}
	}
	all, one := settingOf(t, "tts_lookahead")
	if all.Brain != (host.BrainChoice{Provider: "obey", ObeyProvider: "fx", Model: "a/b"}) || all.Voice.Voice != "bm_george" || all.Worker != (host.BrainChoice{Provider: "claude"}) {
		t.Errorf("%+v %+v %+v", all.Brain, all.Voice, all.Worker)
	}
	if err := changeHostSettings(host.SettingsChange{Set: map[string]any{"tts_lookahead": nil}, Worker: &host.BrainChoice{}}); err != nil {
		t.Fatal(err)
	}
	if all, now := settingOf(t, "tts_lookahead"); now.Value == one.Value || all.Worker != (host.BrainChoice{}) {
		t.Errorf("%+v %+v", now, all.Worker)
	}
}

func TestABadChangeOfSettingsChangesNothing(t *testing.T) {
	dir := personaEnv(t)
	path := filepath.Join(dir, "config.yaml")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []host.SettingsChange{
		{Set: map[string]any{"voice_timers": false, "tts_lookahead": 99.0}},
		{Set: map[string]any{"voice_timers": false, "no_such_key": true}},
		{Set: map[string]any{"voice_timers": false}, Brain: &host.BrainChoice{Provider: "nobody"}},
		{Set: map[string]any{"voice_timers": false}, Voice: &host.VoiceChoice{Provider: "kokoro", Voice: "nobody"}},
		{Set: map[string]any{"voice_timers": false}, Voice: &host.VoiceChoice{}},
		{Set: map[string]any{"voice_timers": false}, Worker: &host.BrainChoice{Provider: "nobody"}},
	} {
		wantHostRefusal(t, changeHostSettings(change), http.StatusBadRequest, "")
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Errorf("changed:\n%s", after)
	}
}

func TestAModeTheNewRecognizerLacksIsDropped(t *testing.T) {
	personaEnv(t)
	if err := changeHostSettings(host.SettingsChange{Set: map[string]any{"stt_provider": "sherpa", "stt_mode": "streaming"}}); err != nil {
		t.Fatal(err)
	}
	if err := changeHostSettings(host.SettingsChange{Set: map[string]any{"stt_provider": "whispercpp"}}); err != nil {
		t.Fatal(err)
	}
	if _, one := settingOf(t, "stt_mode"); one.Value != "" {
		t.Errorf("%+v", one)
	}
}

func TestEveryProviderHasASettingForItsModel(t *testing.T) {
	personaEnv(t)
	for _, spec := range brain.Providers() {
		writes, err := brainWrites(&config.Config{}, host.BrainChoice{Provider: spec.Name, Model: "m"})
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range writes {
			if _, ok := config.SpecFor(w.Key); !ok {
				t.Errorf("%s: no setting %s", spec.Name, w.Key)
			}
		}
	}
}
