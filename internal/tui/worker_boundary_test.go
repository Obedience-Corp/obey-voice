package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func boundaryRow(t *testing.T, m settingsModel) settingRow {
	t.Helper()
	for _, row := range m.workerRows() {
		if row.key == "voice_worker_boundary" {
			return row
		}
	}
	t.Fatal("the Worker section has no row for it")
	return settingRow{}
}

func TestSettingsKeepJobsInTheProjectFolder(t *testing.T) {
	for _, mode := range []config.WorkerMode{"", config.WorkerModeTiered} {
		cfg := &config.Config{BrainProvider: "ollama"}
		if mode != "" {
			cfg.VoiceWorkers = config.DefaultVoiceWorkers()
			cfg.VoiceWorkers.Mode = mode
		}
		saved := map[string]any{}
		m := settingsModel{cfg: cfg, saveConfig: func(key string, value interface{}) error { saved[key] = value; return nil }}
		row := boundaryRow(t, m)
		if row.name != config.WorkerBoundaryTitle || row.value != onOff(false) {
			t.Fatalf("row = %q %q", row.name, row.value)
		}
		row.run(&m)
		if saved["voice_worker_boundary"] != true || boundaryRow(t, m).value != onOff(true) {
			t.Fatalf("saved %v, shows %q", saved, boundaryRow(t, m).value)
		}
		m.saveConfig = func(string, interface{}) error { return errors.New("disk full") }
		row.run(&m)
		if !m.cfg.VoiceWorkerBoundary || !strings.Contains(m.message, "disk full") {
			t.Fatalf("a failed save changed it: %v %q", m.cfg.VoiceWorkerBoundary, m.message)
		}
	}
}

func TestPersonaFormKeepJobsIn(t *testing.T) {
	m := newPersonas(&config.Config{VoiceWorkerBoundary: true})
	m.formMode = "edit"
	m.prefillWorker(&persona.Profile{ID: "ada"})
	m.setFormRow(formRowWorkerBoundary)
	if line := m.workerBoundaryLine(); !strings.Contains(line, "Keep jobs in") || !strings.Contains(line, "✓ (default) on") {
		t.Fatalf("inherited row = %q", line)
	}
	press := func(key tea.KeyType) {
		t.Helper()
		next, _ := m.updateForm(tea.KeyMsg{Type: key})
		m = next
	}
	press(tea.KeyRight)
	if got := m.formBrain().WorkerBoundary; got == nil || !*got {
		t.Fatalf("on = %v", got)
	}
	press(tea.KeyRight)
	if got := m.formBrain().WorkerBoundary; got == nil || *got || !strings.Contains(m.workerBoundaryLine(), "✓ off") {
		t.Fatalf("off = %v, %q", got, m.workerBoundaryLine())
	}
	press(tea.KeyRight)
	if got := m.formBrain().WorkerBoundary; got != nil {
		t.Fatalf("default = %v", *got)
	}
	m.prefillWorker(&persona.Profile{ID: "ada", Brain: persona.Brain{WorkerBoundary: new(false)}})
	if got := m.workerBoundaryChoice(); got != "off" {
		t.Fatalf("a saved choice shows as %q", got)
	}
	if !isCycleRow(formRowWorkerBoundary) || m.formRowHelp() == "" {
		t.Fatal("the row cannot be changed or is not explained")
	}
}
