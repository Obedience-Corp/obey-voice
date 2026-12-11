package config

import (
	"os"
	"path/filepath"
	"testing"
)

// `config` and `config get` showed voice_frontend = off (the schema default)
// on a Mac whose file held only voice_frontend_enabled: true, while the app
// ran nlms. What they report must be what a load uses.
func TestGetReportsTheVoiceFrontendALoadUses(t *testing.T) {
	for _, tt := range []struct {
		name, file, env string
		want, source    string
	}{
		{"older key on", "voice_frontend_enabled: true\n", "", VoiceFrontendNLMS, SourceFile},
		{"older key off", "voice_frontend_enabled: false\n", "", VoiceFrontendOff, SourceFile},
		{"nothing set", "tts_voice: x\n", "", VoiceFrontendOff, SourceDefault},
		{"new key wins", "voice_frontend_enabled: true\nvoice_frontend: off\n", "", VoiceFrontendOff, SourceFile},
		{"environment wins", "voice_frontend_enabled: true\n", "off", VoiceFrontendOff, SourceEnv},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resetViper(t)
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.file), 0o600); err != nil {
				t.Fatal(err)
			}
			orig := configFile
			configFile = path
			t.Cleanup(func() { configFile = orig })
			t.Setenv("VOICE_FRONTEND", tt.env)

			cfg, err := LoadRaw()
			if err != nil {
				t.Fatalf("LoadRaw: %v", err)
			}
			if got := VoiceFrontendOf(cfg); got != tt.want {
				t.Fatalf("load uses %q, want %q", got, tt.want)
			}
			if got := Get("voice_frontend"); got != tt.want {
				t.Errorf("Get = %v, but a load uses %q", got, tt.want)
			}
			value, _, _ := ValueFor("voice_frontend")
			if value.Value != tt.want || value.Source != tt.source {
				t.Errorf("ValueFor = %v (%s), want %q (%s)", value.Value, value.Source, tt.want, tt.source)
			}
		})
	}
}

func TestGetReportsTheBargeInThresholdALoadUses(t *testing.T) {
	resetViper(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("voice_frontend: webrtc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	orig := configFile
	configFile = path
	t.Cleanup(func() { configFile = orig })

	cfg, err := LoadRaw()
	if err != nil {
		t.Fatalf("LoadRaw: %v", err)
	}
	if got := Get("barge_in_vad_threshold"); got != cfg.BargeInVADThreshold {
		t.Errorf("Get = %v, but a load uses %v", got, cfg.BargeInVADThreshold)
	}
}
