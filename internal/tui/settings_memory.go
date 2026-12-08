package tui

import (
	"fmt"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	tea "github.com/charmbracelet/bubbletea"
)

func (m settingsModel) memoryRows() []settingRow {
	if m.cfg.BrainProvider != "ollama" {
		return nil
	}
	sizes := append([]int{config.ConversationMemoryModelMax}, config.ConversationMemorySizes...)
	labels := make([]string, len(sizes))
	for i, size := range sizes {
		labels[i] = conversationMemoryLabel(size)
	}
	current := -1
	value := fmt.Sprintf("Custom (%d / %d)", m.cfg.OllamaNumCtx, m.cfg.ContinuityNumCtxCeil)
	for i, size := range sizes {
		if m.cfg.OllamaNumCtx == size && m.cfg.ContinuityNumCtxCeil == size {
			current = i
			value = labels[i]
		}
	}
	return []settingRow{m.memoryRow(sizes, labels, current, value), m.compactModelRow()}
}

func (m settingsModel) memoryRow(sizes []int, labels []string, current int, value string) settingRow {
	return settingRow{key: "ollama_num_ctx", name: "Conversation memory", kind: rowChoice, value: value, options: labels, current: current, applies: appliesNextConversation,
		help: "How much the conversation remembers before it compacts. Sets its window and ceiling together; workers keep their own window. A larger window keeps more history and makes a cold turn slower to read. Lowered to the model's maximum when larger. A persona can set its own in /personas.",
		set: func(m *settingsModel, i int) tea.Cmd {
			if i < 0 || i >= len(sizes) {
				return nil
			}
			save := m.saveMemory
			if save == nil {
				save = config.SetConversationMemory
			}
			if err := save(sizes[i]); err != nil {
				m.message = "Conversation memory was not saved: " + err.Error()
				return nil
			}
			m.cfg.OllamaNumCtx = sizes[i]
			m.cfg.ContinuityNumCtxCeil = sizes[i]
			m.message = "Conversation memory saved; applies to the next conversation"
			return nil
		}}
}

// compactModelRow picks the model that summarizes the conversation when it
// is compacted. Default follows config.CompactModelOf.
func (m settingsModel) compactModelRow() settingRow {
	options := []string{"default"}
	for _, model := range m.modelItems {
		if model != "default" {
			options = append(options, model)
		}
	}
	value := strings.TrimSpace(m.cfg.CompactModel)
	if value == "" {
		value = "default"
	}
	row := settingRow{key: "compact_model", name: "Compaction model", kind: rowPick, value: value, options: options, current: indexOf(options, value), applies: appliesNextConversation,
		help: "Which model summarizes the conversation when it is compacted. A smaller model reads the whole conversation much faster. Default uses the worker model when the worker runs on the same Ollama server, otherwise the conversation's model. A conversation too long for it is summarized by the conversation's model.",
		set: func(m *settingsModel, i int) tea.Cmd {
			if i < 0 || i >= len(options) {
				return nil
			}
			save := m.saveConfig
			if save == nil {
				save = config.SetAndSave
			}
			model := options[i]
			if model == "default" {
				model = ""
			}
			if err := save("compact_model", model); err != nil {
				m.message = "Compaction model was not saved: " + err.Error()
				return nil
			}
			m.cfg.CompactModel = model
			m.message = "Compaction model set to " + options[i] + "; applies to the next conversation"
			return nil
		}}
	if value == "default" {
		if resolved := config.CompactModelOf(m.cfg); resolved != "" {
			row.detail = "uses " + resolved
		} else {
			row.detail = "uses the conversation's model"
		}
	}
	return row
}

// conversationMemoryLabel names a conversation window: Model maximum for 0.
func conversationMemoryLabel(tokens int) string {
	if tokens == config.ConversationMemoryModelMax {
		return "Model maximum"
	}
	return contextTokens(tokens)
}
