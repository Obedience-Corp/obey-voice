//go:build integration

package cmd

import "github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"

// CheckChatCommands accepts any list: the integration binary is built without
// the terminal app, so it has no conversation commands to check against and
// never offers them.
func CheckChatCommands([]string) error { return nil }

// addProductCommands is empty here: the background assistant needs the voice
// runtime, which the integration binary does not have.
func addProductCommands() {}

// applyProductColours paints command output only: the integration binary has
// no conversation screen and no voice loop to colour.
func applyProductColours(p config.Palette) { applyPalette(p) }
