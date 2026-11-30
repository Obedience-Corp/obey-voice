//go:build !integration

package cmd

import (
	"image/color"

	lipglossv2 "charm.land/lipgloss/v2"
	"github.com/charmbracelet/fang"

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

// helpColours paints --help and command errors in the product's colours. A
// role the palette leaves empty keeps the help's own colour for it, and Obey
// Voice, with no palette, keeps the help as it was.
func helpColours(p config.Palette) []fang.Option {
	if p.IsZero() {
		return nil
	}
	return []fang.Option{fang.WithColorSchemeFunc(func(c lipglossv2.LightDarkFunc) fang.ColorScheme {
		scheme := fang.DefaultColorScheme(c)
		set := func(dst *color.Color, hex string) {
			if hex != "" {
				*dst = lipglossv2.Color(hex)
			}
		}
		set(&scheme.Base, p.Text)
		set(&scheme.Description, p.Text)
		set(&scheme.Argument, p.Text)
		set(&scheme.Title, p.Accent)
		set(&scheme.Program, p.Accent)
		set(&scheme.Command, p.Accent)
		set(&scheme.Flag, p.Hearing)
		set(&scheme.QuotedString, p.Hearing)
		set(&scheme.DimmedArgument, p.Dim)
		set(&scheme.Comment, p.Dim)
		set(&scheme.FlagDefault, p.Dim)
		set(&scheme.Help, p.Dim)
		set(&scheme.Dash, p.Dim)
		set(&scheme.Codeblock, p.Raised)
		set(&scheme.ErrorHeader[0], p.Background)
		set(&scheme.ErrorHeader[1], p.Error)
		set(&scheme.ErrorDetails, p.Error)
		return scheme
	})}
}
