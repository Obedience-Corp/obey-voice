//go:build !integration

package cmd

import (
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func commandNames() []string {
	var names []string
	for _, command := range rootCmd.Commands() {
		names = append(names, command.Name())
	}
	return names
}

// restoreRoot puts the shared command tree back after a test names it for
// another product.
func restoreRoot(t *testing.T) {
	t.Helper()
	use, short, long := rootCmd.Use, rootCmd.Short, rootCmd.Long
	commands := slices.Clone(rootCmd.Commands())
	completion := rootCmd.CompletionOptions.DisableDefaultCmd
	t.Cleanup(func() {
		rootCmd.Use, rootCmd.Short, rootCmd.Long = use, short, long
		rootCmd.CompletionOptions.DisableDefaultCmd = completion
		rootCmd.RemoveCommand(rootCmd.Commands()...)
		rootCmd.AddCommand(commands...)
	})
}

// Obey Voice keeps its whole command line, and so does a product that names
// no commands.
func TestEveryCommandIsKeptUnlessAProductNamesItsOwn(t *testing.T) {
	restoreRoot(t)
	before := commandNames()
	applyProduct()
	if got := commandNames(); !slices.Equal(got, before) || rootCmd.Use != "obey-voice" {
		t.Fatalf("Obey Voice's command line changed: %q as %q", got, rootCmd.Use)
	}
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora"})
	applyProduct()
	if got := commandNames(); !slices.Equal(got, before) {
		t.Errorf("a product with no list lost commands: %q", got)
	}
}

// A product's list is its whole command line. What it leaves out does not
// exist: it is not in --help and it does not run.
func TestProductKeepsOnlyTheCommandsItNames(t *testing.T) {
	restoreRoot(t)
	config.SetProductForTest(t, config.Product{
		Name: "Nora", Slug: "nora", Tagline: "answers to its name",
		Commands: []string{"continue", "config", "doctor"},
	})
	applyProduct()

	// help is cobra's own, added on first use and always kept, so whether it
	// is in the tree yet depends on what ran before.
	got := slices.DeleteFunc(commandNames(), func(name string) bool { return name == "help" })
	slices.Sort(got)
	if strings.Join(got, " ") != "config continue doctor" {
		t.Fatalf("commands = %q", got)
	}
	if rootCmd.Use != "nora" || !rootCmd.CompletionOptions.DisableDefaultCmd {
		t.Errorf("use = %q, completion left for cobra to add = %v", rootCmd.Use, !rootCmd.CompletionOptions.DisableDefaultCmd)
	}
	for _, gone := range []string{"audiobook", "meeting", "serve", "persona"} {
		if found, _, err := rootCmd.Find([]string{gone}); err == nil && found != rootCmd {
			t.Errorf("%s still resolves to a command", gone)
		}
	}
	if found, _, _ := rootCmd.Find([]string{"config", "get"}); found == nil || found.Name() != "get" {
		t.Error("a kept command lost its own subcommands")
	}
}

func TestProductMayKeepCompletion(t *testing.T) {
	restoreRoot(t)
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora", Commands: []string{"config", "completion"}})
	applyProduct()
	if rootCmd.CompletionOptions.DisableDefaultCmd {
		t.Error("completion was named and still switched off")
	}
}

func TestCheckCommands(t *testing.T) {
	if err := CheckCommands([]string{"config", "models", "continue", "completion", "help"}); err != nil {
		t.Errorf("real commands: %v", err)
	}
	if err := CheckCommands(nil); err != nil {
		t.Errorf("no list: %v", err)
	}
	for _, bad := range []string{"configure", "get", "", "Config"} {
		if err := CheckCommands([]string{"config", bad}); err == nil || !strings.Contains(err.Error(), `"`+bad+`"`) {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
	var _ *cobra.Command = rootCmd
}
