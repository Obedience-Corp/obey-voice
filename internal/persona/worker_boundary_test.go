package persona

import (
	"slices"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func TestAPersonaChoosesWhetherItsJobsStayInTheFolder(t *testing.T) {
	for _, tt := range []struct {
		name     string
		settings bool
		own      *bool
		want     bool
	}{
		{"follows settings off", false, nil, false},
		{"follows settings on", true, nil, true},
		{"its own on", false, new(true), true},
		{"its own off", true, new(false), false},
	} {
		for _, mode := range []config.WorkerMode{"", config.WorkerModeTiered} {
			t.Run(tt.name+" "+string(mode), func(t *testing.T) {
				cfg := &config.Config{BrainProvider: "ollama", WorkDir: t.TempDir(), VoiceWorkerBoundary: tt.settings}
				if mode != "" {
					cfg.VoiceWorkers = config.DefaultVoiceWorkers()
					cfg.VoiceWorkers.Mode = mode
				}
				p := &Profile{ID: "ada", Brain: Brain{WorkerBoundary: tt.own}}
				if got := slices.Contains(OverriddenKeys(cfg, p), "voice_worker_boundary"); got != (tt.own != nil) {
					t.Errorf("reported as the persona's own = %v", got)
				}
				Apply(cfg, p)
				if got := config.WorkerBrainConfig(cfg).WorkerBoundary != ""; got != tt.want {
					t.Errorf("job kept in the folder = %v, want %v", got, tt.want)
				}
			})
		}
	}
}

func TestTheJobsChoiceIsSavedWithThePersona(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	p, err := CreateWithOpts(&config.Config{BrainProvider: "ollama"}, CreateOpts{DisplayName: "Ada", SystemPrompt: "x", Brain: Brain{WorkerBoundary: new(true)}})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := Load(p.ID)
	if err != nil || saved.Brain.WorkerBoundary == nil || !*saved.Brain.WorkerBoundary {
		t.Fatalf("created = %+v, %v", saved, err)
	}
	for _, want := range []*bool{new(false), nil} {
		brain := saved.Brain
		brain.WorkerBoundary = want
		if _, err := UpdateStack(p.ID, brain, saved.TTS); err != nil {
			t.Fatal(err)
		}
		got, err := Load(p.ID)
		if err != nil || (got.Brain.WorkerBoundary == nil) != (want == nil) || (want != nil && *got.Brain.WorkerBoundary != *want) {
			t.Fatalf("saved %v, read %+v, %v", want, got, err)
		}
	}
}
