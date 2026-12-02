package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/discovery"
	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

var testObeyPairs = discovery.ObeyPairs{
	Pairs:     []string{"local/small:1b", "router/vendor/model-x"},
	Providers: []string{"local", "router", "slow"},
}

func obeyPairsForm(t *testing.T, p *persona.Profile) (personasModel, *int) {
	t.Helper()
	m := newPickerPersonas(t, &config.Config{BrainProvider: "ollama"}, p)
	m.brainModels.discover = func(context.Context, *config.Config) []discovery.ProviderInfo {
		return fakeScan(map[string][]string{"ollama": {"local-model"}})
	}
	loads := 0
	m.brainModels.obey.load = func(context.Context, *config.Config) (discovery.ObeyPairs, error) {
		loads++
		return testObeyPairs, nil
	}
	m.cursor = 0
	return m, &loads
}

// deliverObeyPairs hands an Obey pair scan result back to the form.
func deliverObeyPairs(m personasModel, cmd tea.Cmd) personasModel {
	if cmd == nil {
		return m
	}
	if msg, ok := cmd().(personaObeyPairsMsg); ok {
		m, _ = m.Update(msg)
	}
	return m
}

func TestPersonaObeyModelRowListsDaemonPairsAndSavesBoth(t *testing.T) {
	m, loads := obeyPairsForm(t, &persona.Profile{ID: "test", DisplayName: "Test"})
	m.beginEditAt(formRowName)
	if *loads != 0 {
		t.Fatalf("obey pairs loaded %d times before the form chose obey", *loads)
	}

	m.setFormRow(formRowBrainProvider)
	for i := 0; i < len(stackBrainProviders()) && providerAt(stackBrainProviders(), m.brainProviderIdx) != "obey"; i++ {
		var cmd tea.Cmd
		m, cmd = m.updateForm(tea.KeyMsg{Type: tea.KeyRight})
		m = deliverObeyPairs(m, cmd)
	}
	if providerAt(stackBrainProviders(), m.brainProviderIdx) != "obey" {
		t.Fatal("obey is not a brain provider row")
	}
	if *loads != 1 {
		t.Fatalf("choosing obey loaded the pairs %d times, want 1", *loads)
	}

	m.setFormRow(formRowBrainModel)
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyRight})
	if b := m.formBrain(); b.ObeyProvider != "local" || b.Model != "small:1b" {
		t.Fatalf("first pair saved as provider=%q model=%q", b.ObeyProvider, b.Model)
	}
	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyRight})
	if b := m.formBrain(); b.Provider != "obey" || b.ObeyProvider != "router" || b.Model != "vendor/model-x" {
		t.Fatalf("second pair saved as %+v, want router + vendor/model-x", b)
	}
	if !strings.Contains(stripANSI(m.View()), "router/vendor/model-x") {
		t.Fatalf("model row does not show the pair:\n%s", stripANSI(m.View()))
	}
}

func TestPersonaObeyEditKeepsTheSavedPairWhileTheDaemonIsSlowOrDown(t *testing.T) {
	saved := &persona.Profile{ID: "test", DisplayName: "Test", Brain: persona.Brain{Provider: "obey", ObeyProvider: "router", Model: "vendor/model-x"}}
	m, _ := obeyPairsForm(t, saved)
	m.beginEditAt(formRowName)
	if !m.brainModels.obey.loading {
		t.Fatal("editing an obey persona did not start the pair scan")
	}

	// Before the daemon answers the saved pair must survive a save untouched.
	if got := m.stackModelLabel(); got != "router/vendor/model-x" {
		t.Fatalf("model row = %q, want the saved pair", got)
	}
	if b := m.formBrain(); b.ObeyProvider != "router" || b.Model != "vendor/model-x" {
		t.Fatalf("pending scan saved %+v", b)
	}

	m, _ = m.Update(personaObeyPairsMsg{seq: m.brainModels.obey.seq, err: errors.New("daemon not running")})
	if b := m.formBrain(); b.ObeyProvider != "router" || b.Model != "vendor/model-x" {
		t.Fatalf("failed scan changed the saved pair to %+v", b)
	}
	if note := m.stackModelNote(); !strings.Contains(note, "did not answer") {
		t.Fatalf("failed scan note = %q", note)
	}
}

func TestPersonaObeyCustomBareModelKeepsTheAppDaemonProvider(t *testing.T) {
	m, _ := obeyPairsForm(t, &persona.Profile{ID: "test", DisplayName: "Test", Brain: persona.Brain{Provider: "obey"}})
	m.beginEditAt(formRowName)
	m, _ = m.Update(personaObeyPairsMsg{seq: m.brainModels.obey.seq, pairs: testObeyPairs})
	m.setFormRow(formRowBrainModel)

	m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyLeft})
	if !m.brainModels.custom {
		t.Fatal("← from (default) did not reach (custom)")
	}
	for _, r := range "vendor/model-x" {
		m, _ = m.updateForm(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	// "vendor" is not a daemon provider: the whole text is a model id.
	if b := m.formBrain(); b.ObeyProvider != "" || b.Model != "vendor/model-x" {
		t.Fatalf("bare custom model saved as %+v", b)
	}
}
