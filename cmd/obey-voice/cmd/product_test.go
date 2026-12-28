//go:build !integration

package cmd

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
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
		applyProductColours(config.Palette{})
		rootCmd.Use, rootCmd.Short, rootCmd.Long = use, short, long
		rootCmd.CompletionOptions.DisableDefaultCmd = completion
		rootCmd.RemoveCommand(rootCmd.Commands()...)
		// The host's help was written for the product, so it is made again.
		for i, command := range commands {
			if command.Name() == "host" {
				commands[i] = newHostCmd()
			}
		}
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
	// A product has everything Obey Voice has, and its background assistant.
	got := commandNames()
	for _, name := range before {
		if !slices.Contains(got, name) {
			t.Errorf("a product with no list lost %q", name)
		}
	}
	if !slices.Contains(got, "background") || len(got) != len(before)+1 {
		t.Errorf("a product with no list has %q, want Obey Voice's commands and background", got)
	}
}

// The background assistant is a product's: started at login, answering to its
// name. Obey Voice has no such command, and a product that names its
// commands has it only by naming it.
func TestBackgroundIsAProductCommand(t *testing.T) {
	restoreRoot(t)
	applyProduct()
	if slices.Contains(commandNames(), "background") {
		t.Fatal("Obey Voice has a background command")
	}
	if err := CheckCommands([]string{"config", "background"}); err != nil {
		t.Fatalf("a product cannot name background: %v", err)
	}

	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora", Command: "nora", Commands: []string{"config"}})
	applyProduct()
	if slices.Contains(commandNames(), "background") {
		t.Fatal("a product that did not name background has it")
	}

	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora", Command: "nora", Commands: []string{"config", "background"}})
	applyProduct()
	applyProduct() // twice must not add it twice
	var background *cobra.Command
	count := 0
	for _, command := range rootCmd.Commands() {
		if command.Name() == "background" {
			background, count = command, count+1
		}
	}
	if count != 1 {
		t.Fatalf("background appears %d times", count)
	}
	var subs []string
	for _, sub := range background.Commands() {
		// Hidden: the agent, which is not ready to be offered.
		if !sub.Hidden {
			subs = append(subs, sub.Name())
		}
	}
	slices.Sort(subs)
	if want := []string{"clear", "install", "run", "start", "status", "stop", "uninstall"}; !slices.Equal(subs, want) {
		t.Fatalf("background has %q, want %q", subs, want)
	}
	if !strings.Contains(background.Long, "nora background install") || strings.Contains(background.Long, "obey-voice") {
		t.Fatalf("background help does not speak for the product:\n%s", background.Long)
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

// A product's palette reaches the command line's own output, and Obey Voice
// keeps the colours it had.
func TestProductPaletteColoursCommandOutput(t *testing.T) {
	restoreRoot(t)
	before := titleStyle.GetForeground()
	applyProduct()
	if titleStyle.GetForeground() != before {
		t.Fatal("Obey Voice's title colour changed")
	}
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora", Palette: config.Palette{Accent: "#fb7185"}})
	applyProduct()
	if got := titleStyle.GetForeground(); got != lipgloss.Color("#fb7185") {
		t.Errorf("title = %v, want the product's accent", got)
	}
	if got := failStyle.GetForeground(); got != lipgloss.Color("196") {
		t.Errorf("a role the product left empty changed: fail = %v", got)
	}
}

// --help takes the product's colours too, and Obey Voice's help is left alone.
func TestHelpIsColouredOnlyForAProductWithAPalette(t *testing.T) {
	if got := helpColours(config.Palette{}); got != nil {
		t.Fatalf("Obey Voice's help got %d colour options", len(got))
	}
	if got := helpColours(config.Palette{Accent: "#fb7185"}); len(got) != 1 {
		t.Fatalf("a product's help got %d colour options, want 1", len(got))
	}
}

func TestDoctorIsTitledWithTheProductName(t *testing.T) {
	out, _ := runDoctorCmd(t, &config.Config{}, t.TempDir(), okLookPath, nil, false)
	if !strings.Contains(out, "Obey Voice Doctor") {
		t.Fatalf("obey-voice doctor title missing:\n%s", out)
	}
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora"})
	out, _ = runDoctorCmd(t, &config.Config{}, t.TempDir(), okLookPath, nil, false)
	if !strings.Contains(out, "Nora Doctor") || strings.Contains(out, "Obey Voice Doctor") {
		t.Fatalf("product doctor title wrong:\n%s", out)
	}
}

func TestStartupNamesOnlyModelsItDownloads(t *testing.T) {
	var got []string
	report := downloadsOnly(func(name string, pct float64) { got = append(got, fmt.Sprintf("%s %.0f", name, pct)) })
	report(config.AssetProgress{Asset: "present.onnx", Phase: "skipped", Pct: 100})
	report(config.AssetProgress{Asset: "missing.onnx", Phase: "start"})
	report(config.AssetProgress{Asset: "missing.onnx", Phase: "download", Pct: 40})
	report(config.AssetProgress{Asset: "missing.onnx", Phase: "done", Pct: 100})
	if want := []string{"missing.onnx 0", "missing.onnx 40", "missing.onnx 100"}; !slices.Equal(got, want) {
		t.Fatalf("reported %v, want %v", got, want)
	}
}

// A product can be used from other devices too. What it says there is its own:
// its command, its name, and that name on the devices, where Obey Voice on the
// same computer has the computer's.
func TestAProductLetsDevicesConnectAsItself(t *testing.T) {
	restoreRoot(t)
	computer := hostctl.DefaultName()
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora", Command: "nora", Commands: []string{"host"}})
	applyProduct()
	control, err := hostControl()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := control.Settings(); err != nil {
		t.Error(err)
	}
	if got := hostctl.DefaultName(); got != "Nora" || got == computer {
		t.Errorf("devices see %q, and Obey Voice beside it as %q", got, computer)
	}
	host, _, err := rootCmd.Find([]string{"host"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(host.Long, "nora host on ") || strings.Contains(host.Long+host.Short, "bey-voice") || strings.Contains(host.Long+host.Short, "Obey Voice") {
		t.Errorf("the help of host:\n%s\n%s", host.Short, host.Long)
	}
}

// One that answers whatever it hears is not left listening after its window
// closes: the chat has a conversation of its own, and it ends with the window.
func TestAnAssistantWithNoWakeNameIsNotLeftRunning(t *testing.T) {
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora-with-no-wake-name"})
	var out strings.Builder
	if opened, err := openWindowOnAgent(t.Context(), false, &out); opened || err != nil || out.Len() > 0 {
		t.Errorf("opened %v, %v, and said %q", opened, err, &out)
	}
}
