//go:build integration

package cmd

// CheckChatCommands accepts any list: the integration binary is built without
// the terminal app, so it has no conversation commands to check against and
// never offers them.
func CheckChatCommands([]string) error { return nil }

// addProductCommands is empty here: the background assistant needs the voice
// runtime, which the integration binary does not have.
func addProductCommands() {}
