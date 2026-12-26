package tui

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/voicesample"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

type addVoiceDemo struct{ personasModel }

func (d addVoiceDemo) Init() tea.Cmd { return nil }

func (d addVoiceDemo) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyMsg); ok && key.String() == "ctrl+c" {
		return d, tea.Quit
	}
	var cmd tea.Cmd
	d.personasModel, cmd = d.personasModel.Update(msg)
	return d, cmd
}

const simulatedRate = 48000

// simulateRecording plays talk into a recording faster than life, so the demo
// does not take 15 seconds.
func simulateRecording(ctx context.Context, talk []float32, on func([]float32)) (int, error) {
	const block = 2400
	tick := time.NewTicker(time.Second * block / simulatedRate / 3)
	defer tick.Stop()
	for at := 0; at+block <= len(talk); at += block {
		part := talk[at : at+block]
		swell := float32(0.35 + 0.65*math.Abs(math.Sin(float64(at)/17000)))
		for i := range part {
			part[i] *= swell
		}
		on(part)
		select {
		case <-ctx.Done():
			return simulatedRate, nil
		case <-tick.C:
		}
	}
	return simulatedRate, nil
}

// TestAddVoiceDemo is the screen the demos/add-voice tapes drive: the real
// Personas form with a simulated reader, recogniser and speaker, and a
// throwaway voice folder.
func TestAddVoiceDemo(t *testing.T) {
	if os.Getenv("OBEY_VOICE_ADD_VOICE_DEMO") == "" {
		t.Skip("run by the demos/add-voice tapes")
	}
	m := addVoicePersonas(t, addVoiceDeps{
		microphones: func(context.Context) ([]string, error) { return []string{"USB Recorder"}, nil },
		record: func(ctx context.Context, _ string, on func([]float32)) (int, error) {
			return simulateRecording(ctx, hissyTalk(simulatedRate, 60), on)
		},
		recordComputer: func(ctx context.Context, on func([]float32)) (int, error) {
			return simulateRecording(ctx, syntheticTalk(simulatedRate, 60), on)
		},
		readFile: voicesample.ReadFile,
		transcribe: func(context.Context, *config.Config, voicesample.Sample) (string, error) {
			time.Sleep(1200 * time.Millisecond)
			return voicesample.Scripts()[2].Text, nil
		},
	})
	m.nameInput.SetValue("Harbor guide")
	m.preview.newPreviewPlayer = func() audio.Engine { return newFakePreviewPlayer() }
	m.preview.ensure = func(context.Context, *config.Config, func(string, float64)) error { return nil }
	m.preview.newTTS = func(*config.Config) (tts.Provider, func(), error) { return fakePreviewTTS{}, nil, nil }
	if _, err := tea.NewProgram(addVoiceDemo{m}, tea.WithAltScreen()).Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(config.Drama3VoicesDir(m.cfg.ModelsDir), "harbor", "voice.json")); err != nil {
		t.Fatalf("the demo saved no voice: %v", err)
	}
}
