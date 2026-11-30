package ui

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// Shared palette for the conversation display, matching the TUI's colors.
var (
	titleStyle  lipgloss.Style
	dimStyle    lipgloss.Style
	userStyle   lipgloss.Style
	agentStyle  lipgloss.Style
	statusStyle lipgloss.Style
	errorStyle  lipgloss.Style
	bannerStyle lipgloss.Style
)

func init() { ApplyPalette(config.Palette{}) }

// ApplyPalette rebuilds the plain conversation display's styles in a
// product's colours. A role the palette leaves empty keeps Obey Voice's.
func ApplyPalette(p config.Palette) {
	pick := func(obeyVoice, product string) lipgloss.Color {
		if product != "" {
			return lipgloss.Color(product)
		}
		return lipgloss.Color(obeyVoice)
	}
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(pick("205", p.Accent))
	dimStyle = lipgloss.NewStyle().Foreground(pick("240", p.Dim))
	userStyle = lipgloss.NewStyle().Bold(true).Foreground(pick("39", p.User))
	agentStyle = lipgloss.NewStyle().Bold(true).Foreground(pick("205", p.Agent))
	statusStyle = lipgloss.NewStyle().Foreground(pick("40", p.Status))
	errorStyle = lipgloss.NewStyle().Bold(true).Foreground(pick("196", p.Error))
	bannerStyle = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(pick("205", p.Accent)).
		Padding(0, 2).
		MarginLeft(2)
}
