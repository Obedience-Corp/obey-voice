package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// Every word here is also the name of a key. Arriving whole, each used to act
// as that key: "right" moved the cursor and vanished, "enter" sent the draft.
func TestAWordThatArrivesAtOnceIsTypedNotPressed(t *testing.T) {
	for _, word := range []string{
		"right", "left", "up", "down", "home", "end", "enter", "esc", "tab",
		"delete", "backspace", "pgup", "pgdown", "f2", "f3", "f4", "space",
	} {
		t.Run(word, func(t *testing.T) {
			runner := &sourceRecordingRunner{}
			m := sizedConversation(t, 100, 24)
			m.deps.runner = runner
			for _, key := range []tea.KeyMsg{runes("is"), {Type: tea.KeySpace, Runes: []rune(" ")}, runes(word), {Type: tea.KeySpace, Runes: []rune(" ")}, runes("ok")} {
				m, _ = m.Update(key)
			}
			if got, want := m.input.Value(), "is "+word+" ok"; got != want {
				t.Fatalf("composer = %q, want %q", got, want)
			}
		})
	}
}
