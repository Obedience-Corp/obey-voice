package config

import (
	"os"
	"testing"
)

// voice_job_control is retired: a config that still sets it loads, and the
// key is not shown in Settings or offered as a persona override.
func TestRetiredJobControlKeyStillLoads(t *testing.T) {
	SetConfigDirForTest(t, t.TempDir())
	if err := os.WriteFile(ConfigFile(), []byte("voice_job_control: true\ntts_provider: kokoro\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWithoutHooks()
	if err != nil {
		t.Fatalf("a config setting voice_job_control did not load: %v", err)
	}
	if cfg.TTSProvider != "kokoro" {
		t.Fatalf("tts_provider = %q", cfg.TTSProvider)
	}
	for _, spec := range Schema() {
		if spec.Key == "voice_job_control" && (spec.Group != GroupHidden || spec.PersonaOverridable) {
			t.Fatalf("voice_job_control is still shown: %+v", spec)
		}
	}
}
