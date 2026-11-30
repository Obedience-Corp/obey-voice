package cmd

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// CLI output palette, matching internal/ui and internal/tui so command output
// reads consistently with the TUI and the fang-styled help. lipgloss disables
// color automatically when stdout is not a TTY, so piped output stays plain.
var (
	titleStyle   lipgloss.Style
	sectionStyle lipgloss.Style
	dimStyle     lipgloss.Style
	keyStyle     lipgloss.Style
	valueStyle   lipgloss.Style
	activeStyle  lipgloss.Style
	okStyle      lipgloss.Style
	failStyle    lipgloss.Style
)

func init() { applyPalette(config.Palette{}) }

// applyPalette rebuilds the command-line styles in a product's colours. A
// role the palette leaves empty keeps Obey Voice's colour.
func applyPalette(p config.Palette) {
	pick := func(obeyVoice, product string) lipgloss.Color {
		if product != "" {
			return lipgloss.Color(product)
		}
		return lipgloss.Color(obeyVoice)
	}
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(pick("205", p.Accent))
	sectionStyle = lipgloss.NewStyle().Bold(true).Foreground(pick("39", p.Accent))
	dimStyle = lipgloss.NewStyle().Foreground(pick("240", p.Dim))
	keyStyle = lipgloss.NewStyle().Foreground(pick("252", p.Text))
	valueStyle = lipgloss.NewStyle().Bold(true).Foreground(pick("205", p.Accent))
	activeStyle = lipgloss.NewStyle().Bold(true).Foreground(pick("40", p.Status))
	okStyle = lipgloss.NewStyle().Bold(true).Foreground(pick("40", p.Status))
	failStyle = lipgloss.NewStyle().Bold(true).Foreground(pick("196", p.Error))
}
