package tui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type voiceLoadTickMsg struct{}

func (m conversationModel) voiceLoading() (since time.Time, ok bool) {
	if m.deps.voiceLoading == nil {
		return time.Time{}, false
	}
	return m.deps.voiceLoading()
}

// voiceLoadTick keeps the clock beside a loading voice moving.
func (m conversationModel) voiceLoadTick() tea.Cmd {
	if _, ok := m.voiceLoading(); !ok {
		return nil
	}
	return tea.Every(time.Second, func(time.Time) tea.Msg { return voiceLoadTickMsg{} })
}
