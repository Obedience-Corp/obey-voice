package tui

import tea "github.com/charmbracelet/bubbletea"

// isTypedBurst reports several characters that arrived as one key event.
// Text that reaches the terminal faster than it is read (a dictation tool, a
// paste the terminal did not bracket, a slow connection catching up) comes as
// one event per word, and a word's event is named after the word: "right",
// "enter" and "esc" read as the keys of the same names.
func isTypedBurst(msg tea.KeyMsg) bool {
	return msg.Type == tea.KeyRunes && !msg.Paste && !msg.Alt && len(msg.Runes) > 1
}

// typeBurst handles a burst as the same characters typed one at a time, which
// is what they are. No word in it can then be taken for a key.
func (m conversationModel) typeBurst(msg tea.KeyMsg) (conversationModel, tea.Cmd) {
	var cmds []tea.Cmd
	for _, r := range msg.Runes {
		var cmd tea.Cmd
		m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		cmds = append(cmds, cmd)
	}
	return m, tea.Batch(cmds...)
}
