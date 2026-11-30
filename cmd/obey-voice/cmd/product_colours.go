//go:build !integration

package cmd

import (
	"github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/internal/ui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// applyProductColours paints everything the terminal shows in the product's
// colours: the conversation, command output and the plain voice loop.
func applyProductColours(p config.Palette) {
	applyPalette(p)
	ui.ApplyPalette(p)
	tui.ApplyProductPalette()
}
