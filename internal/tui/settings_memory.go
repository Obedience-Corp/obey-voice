package tui

import (
	"fmt"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	tea "github.com/charmbracelet/bubbletea"
)

func (m settingsModel) memoryRows() []settingRow {
	if m.cfg.BrainProvider != "ollama" {
		return nil
	}
	sizes := config.ConversationMemorySizes
	labels := make([]string, len(sizes))
	for i, size := range sizes {
		labels[i] = memoryLabel(size)
	}
	current := -1
	value := fmt.Sprintf("Custom (%d / %d)", m.cfg.OllamaNumCtx, m.cfg.ContinuityNumCtxCeil)
	for i, size := range sizes {
		if m.cfg.OllamaNumCtx == size && m.cfg.ContinuityNumCtxCeil == size {
			current = i
			value = labels[i]
		}
	}
	return []settingRow{{key: "ollama_num_ctx", name: "Conversation memory", kind: rowChoice, value: value, options: labels, current: current, applies: appliesNextConversation,
		help: "How much the conversation remembers. Sets its window and ceiling together; workers keep their own window. On CUDA, Vulkan or CPU a larger window takes more memory and is lowered to the model's maximum. A model on Ollama's MLX runner always uses its own full window.",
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
		}}}
}

func memoryLabel(tokens int) string {
	if tokens >= 1<<20 && tokens%(1<<20) == 0 {
		return fmt.Sprintf("%dM", tokens>>20)
	}
	return fmt.Sprintf("%dk", tokens>>10)
}
