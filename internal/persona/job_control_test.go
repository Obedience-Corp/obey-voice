package persona

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// brain.job_control is retired: a profile that sets it still loads, binding
// it changes nothing, and no key is claimed for it.
func TestRetiredBrainJobControlLoadsAndIsIgnored(t *testing.T) {
	setConfigDir(t, t.TempDir())
	dir := filepath.Join(Dir(), "robin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "persona.yaml"), []byte("schema: "+Schema+"\nid: robin\ndisplay_name: Robin\nbrain:\n  provider: ollama\n  job_control: true\ntts:\n  provider: kokoro\n  voice: af_heart\nprompts:\n  persona: robin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Load("robin")
	if err != nil {
		t.Fatalf("a profile setting job_control did not load: %v", err)
	}
	for _, global := range []bool{false, true} {
		cfg := &config.Config{BrainProvider: "ollama", VoiceJobControl: global}
		if slices.Contains(OverriddenKeys(cfg, p), "voice_job_control") {
			t.Fatal("voice_job_control is claimed as overridden")
		}
		Apply(cfg, p)
		if cfg.VoiceJobControl != global {
			t.Fatalf("binding the profile changed voice_job_control to %t", cfg.VoiceJobControl)
		}
	}
	if slices.Contains(OverridableKeys(), "voice_job_control") {
		t.Fatal("voice_job_control is listed as a persona override")
	}
}

// Saving the stack keeps a retired job_control value as written.
func TestUpdateStackKeepsJobControl(t *testing.T) {
	setConfigDir(t, t.TempDir())
	if err := Write(&Profile{Schema: Schema, ID: "robin", DisplayName: "Robin", Brain: Brain{JobControl: new(true)},
		TTS: TTS{Provider: "kokoro", Voice: "af_heart"}, Prompts: PromptRefs{Persona: "robin"}}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateStack("robin", Brain{Provider: "ollama", Model: "fixture"}, TTS{Provider: "kokoro", Voice: "af_heart"}); err != nil {
		t.Fatal(err)
	}
	p, err := Load("robin")
	if err != nil {
		t.Fatal(err)
	}
	if p.Brain.JobControl == nil || !*p.Brain.JobControl || p.Brain.Model != "fixture" {
		t.Fatalf("brain = %+v", p.Brain)
	}
	data, err := os.ReadFile(p.Path)
	if err != nil || !strings.Contains(string(data), "job_control: true") {
		t.Fatalf("persona.yaml = %s (%v)", data, err)
	}
}

func TestCreateWithOptsKeepsInlineWork(t *testing.T) {
	setConfigDir(t, t.TempDir())
	p, err := CreateWithOpts(&config.Config{BrainProvider: "ollama"}, CreateOpts{
		DisplayName: "Lumen",
		Brain:       Brain{Work: "Inline"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Load(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Brain.Work != config.WorkInline {
		t.Fatalf("created brain = %+v", got.Brain)
	}
}
