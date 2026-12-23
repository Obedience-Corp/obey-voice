package tui

import (
	"context"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/discovery"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// Muse lists its models only when it is started, and then it reads its sign-in
// from the keychain, which macOS may ask the person about. So it is started
// only for someone who picked it.
const museProvider = "muse-spark"

func picksMuse(cfg *config.Config) bool {
	return strings.EqualFold(cfg.BrainProvider, museProvider) || strings.EqualFold(config.VoiceWorkerProviderOf(cfg), museProvider)
}

// personaMuseMsg carries Muse's models back to the form.
type personaMuseMsg struct {
	seq  int
	info discovery.ProviderInfo
}

// loadMuseModels reads Muse's models once per form, when a row describes Muse.
func (m *personasModel) loadMuseModels() tea.Cmd {
	p := &m.brainModels
	if p.discover == nil || p.muse != nil || p.museLoading {
		return nil
	}
	if !strings.EqualFold(m.effectiveStackBrainProvider(), museProvider) && !strings.EqualFold(m.effectiveStackWorkerProvider(), museProvider) {
		return nil
	}
	p.museLoading = true
	seq, cfg := p.seq, m.cfg.Clone()
	return func() tea.Msg {
		return personaMuseMsg{seq: seq, info: discoverProviderModels(context.Background(), cfg, museProvider)}
	}
}

func (m *personasModel) applyMuseModels(msg personaMuseMsg) {
	if msg.seq != m.brainModels.seq {
		return
	}
	m.brainModels.museLoading = false
	m.brainModels.muse = &msg.info
	m.canonicalizeBrainModel()
}

// museModels is what Muse listed. known is false until it has.
func (p personaModelPicker) museModels(worker bool) (models []string, known bool) {
	if p.muse == nil {
		return nil, false
	}
	info := *p.muse
	if worker {
		info = info.ForWorkers()
	}
	return slices.Clone(selectableModels(info.Models)), true
}
