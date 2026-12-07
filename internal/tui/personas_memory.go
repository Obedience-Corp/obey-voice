package tui

import (
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// contextWindowOptions are the Memory row's choices: Settings' window, then
// the model's maximum and each size.
func contextWindowOptions() []int {
	return append([]int{-1, config.ConversationMemoryModelMax}, config.ConversationMemorySizes...)
}

// prefillMemory seeds the Memory and Compaction rows from a profile (nil =
// inherit).
func (m *personasModel) prefillMemory(contextWindow *int, compactModel string) {
	m.contextWindow = cloneIntPtr(contextWindow)
	m.compactModel = strings.TrimSpace(compactModel)
}

func (m *personasModel) cycleContextWindow(delta int) {
	options := contextWindowOptions()
	current := -1
	if m.contextWindow != nil {
		current = *m.contextWindow
	}
	idx := indexOfInt(options, current)
	if idx < 0 {
		idx = 0
	}
	next := options[(idx+delta+len(options))%len(options)]
	if next < 0 {
		m.contextWindow = nil
		return
	}
	m.contextWindow = &next
}

func (m personasModel) contextWindowLabel() string {
	if m.contextWindow != nil {
		return conversationMemoryLabel(*m.contextWindow)
	}
	if m.cfg == nil {
		return stackDefaultLabel
	}
	return stackDefaultLabel + " " + conversationMemoryLabel(m.cfg.OllamaNumCtx)
}

// compactModelOptions are the Compaction row's choices: Settings' model, the
// listed Ollama models, and a saved model the listing does not hold.
func (m personasModel) compactModelOptions() []string {
	out := []string{""}
	models, _ := m.brainModelCatalog("ollama")
	for _, model := range models {
		if model != "" && model != "default" && model != stackDefaultLabel {
			out = append(out, model)
		}
	}
	if m.compactModel != "" && indexOf(out, m.compactModel) < 0 {
		out = append(out, m.compactModel)
	}
	return out
}

func (m *personasModel) cycleCompactModel(delta int) {
	options := m.compactModelOptions()
	idx := max(indexOf(options, m.compactModel), 0)
	m.compactModel = options[(idx+delta+len(options))%len(options)]
}

func (m personasModel) compactModelLabel() string {
	if m.compactModel != "" {
		return m.compactModel
	}
	if model := config.CompactModelOf(m.cfg); model != "" {
		return stackDefaultLabel + " " + model
	}
	return stackDefaultLabel + " its own model"
}

func indexOfInt(list []int, v int) int {
	for i, n := range list {
		if n == v {
			return i
		}
	}
	return -1
}

func cloneIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	n := *v
	return &n
}
