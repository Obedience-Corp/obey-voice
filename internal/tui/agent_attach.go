package tui

// SPIKE (WI-b8d676): a terminal window attached to a chat running with no
// terminal of its own. Throwaway; proves the shape, not the product.

import (
	"context"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// AttachMsg puts a window of this size on the chat. Profile is the window's
// colour support as a termenv profile number.
type AttachMsg struct {
	Width, Height int
	Profile       int
}

// DetachMsg takes the window away.
func DetachMsg() tea.Msg { return detachMsg{} }

type detachMsg struct{}

func setAttachColor(profile int) {
	lipgloss.SetHasDarkBackground(true)
	lipgloss.SetColorProfile(termenv.Profile(profile))
}

// StartAgent runs the chat with no terminal. state receives snapshots as
// StartDesktopController's publish does; frame receives the chat's drawn
// screen whenever it changes while a window is attached, and detached=true
// when the person at the window asked to leave.
func StartAgent(ctx context.Context, rt *ConversationRuntime, state func(DesktopState), frame func(view string, detached bool)) *DesktopController {
	return startHeadless(ctx, rt, state, frame)
}

// Relay hands the chat a message from an attached window: a key press, a
// resize, a mouse event, or AttachMsg / DetachMsg.
func (d *DesktopController) Relay(msg tea.Msg) { d.program.Send(msg) }
