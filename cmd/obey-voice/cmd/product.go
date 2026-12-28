package cmd

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// applyProduct names the command tree after the running product. The tree is
// built at package initialization, before a program can have said which
// product it is, so this runs at the top of Execute.
//
// Obey Voice keeps the text written on rootCmd. Any other product gets its own
// command name and header, so its --help never introduces it as Obey Voice.
func applyProduct() {
	if config.IsObeyVoice() {
		return
	}
	running := config.CurrentProduct()
	applyProductColours(running.Palette)
	addProductCommands()
	if len(running.Commands) > 0 {
		for _, command := range rootCmd.Commands() {
			if !keptCommand(command.Name(), running.Commands) {
				rootCmd.RemoveCommand(command)
			}
		}
		// Cobra adds completion itself at Execute unless told not to.
		rootCmd.CompletionOptions.DisableDefaultCmd = !slices.Contains(running.Commands, "completion")
	}
	for _, command := range rootCmd.Commands() {
		if command.Name() == "host" {
			nameHelpAfter(running, command)
		}
	}
	rootCmd.Use = running.Command
	rootCmd.Short = running.Tagline
	rootCmd.Long = running.Name
	if running.Tagline != "" {
		rootCmd.Long = running.Name + " — " + running.Tagline
	} else {
		rootCmd.Short = running.Name
	}
}

// nameHelpAfter puts the product's name and command in the help of command and
// of everything under it, where Obey Voice's are written.
func nameHelpAfter(running config.Product, command *cobra.Command) {
	theirs := strings.NewReplacer(config.AppName, running.Name, config.AppSlug, running.Command)
	command.Short, command.Long = theirs.Replace(command.Short), theirs.Replace(command.Long)
	for _, under := range command.Commands() {
		nameHelpAfter(running, under)
	}
}

// keptCommand reports whether a product that keeps the commands in kept has
// the one called name. help is not a product's to leave out.
func keptCommand(name string, kept []string) bool {
	return name == "help" || slices.Contains(kept, name)
}

// CheckCommands reports the first name in names that is not a subcommand of
// the application, so a product's list cannot quietly name nothing.
func CheckCommands(names []string) error {
	for _, name := range names {
		// background is added to a product's tree when it starts; see
		// addProductCommands.
		found := name == "completion" || name == "help" || name == "background"
		for _, command := range rootCmd.Commands() {
			found = found || command.Name() == name
		}
		if !found {
			return fmt.Errorf("%q is not a command of the application", name)
		}
	}
	return nil
}
