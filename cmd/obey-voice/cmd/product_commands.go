//go:build !integration

package cmd

import appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"

// CheckChatCommands reports the first name in names that is not a slash
// command of the conversation. It lives here, beside the code that starts the
// terminal app, because the integration build has no terminal app: see
// product_commands_integration.go.
func CheckChatCommands(names []string) error {
	return appTUI.CheckChatCommands(names)
}
