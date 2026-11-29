package tui

import (
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func offeredNames() []string {
	var names []string
	for _, command := range offeredCommands() {
		names = append(names, command.name)
	}
	return names
}

// Obey Voice offers its whole table, and a product that says nothing about
// commands offers it too, with the exit named for itself.
func TestEveryCommandIsOfferedUnlessAProductSaysOtherwise(t *testing.T) {
	if got := offeredCommands(); len(got) != len(slashCommands) {
		t.Fatalf("Obey Voice offers %d of %d commands", len(got), len(slashCommands))
	}
	if quit, _ := commandForToken("/quit"); quit.description != "Exit Obey Voice" {
		t.Fatalf("Obey Voice's /quit = %q", quit.description)
	}

	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora"})
	if got := offeredCommands(); len(got) != len(slashCommands) {
		t.Errorf("a product with no list offers %d of %d commands", len(got), len(slashCommands))
	}
	if quit, _ := commandForToken("/quit"); quit.description != "Exit Nora" {
		t.Errorf("the product's /quit = %q", quit.description)
	}
	if _, ok := commandForToken("/menu"); !ok {
		t.Error("/menu went away for a product that still has a launcher")
	}
}

// A product that opens straight into the conversation has no menu to return
// to. /menu and its alias are unknown commands there, not hidden ones.
func TestChatOnlyProductHasNoMenuCommand(t *testing.T) {
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora", ChatOnly: true})
	for _, token := range []string{"/menu", "/back"} {
		if _, ok := commandForToken(token); ok {
			t.Errorf("%s still runs in a chat-only product", token)
		}
		if _, _, known, _ := parseSlashCommand(token); known {
			t.Errorf("%s still parses as a command in a chat-only product", token)
		}
	}
	if got := len(offeredCommands()); got != len(slashCommands)-1 {
		t.Errorf("%d commands offered, want all but /menu (%d)", got, len(slashCommands)-1)
	}
}

// A product that names its commands offers those, plus the two a person
// always needs: to see what they can do, and to leave.
func TestProductNamesTheCommandsItKeeps(t *testing.T) {
	config.SetProductForTest(t, config.Product{
		Name: "Nora", Slug: "nora", ChatOnly: true,
		ChatCommands: []string{"/clear", "/mute", "/unmute"},
	})
	got := strings.Join(offeredNames(), " ")
	if got != "/help /clear /mute /unmute /quit" {
		t.Fatalf("offered = %q", got)
	}
	for _, gone := range []string{"/settings", "/personas", "/workers", "/work", "/record", "/mic"} {
		if _, ok := commandForToken(gone); ok {
			t.Errorf("%s still runs", gone)
		}
	}
	// A typo is corrected only toward a command the product has.
	if suggestion := suggestSlashCommand("/setings"); suggestion != "" {
		t.Errorf("a command the product left out was suggested: %q", suggestion)
	}
	if suggestion := suggestSlashCommand("/unmut"); suggestion != "/unmute" {
		t.Errorf("suggestion for /unmut = %q", suggestion)
	}
}

func TestCheckChatCommands(t *testing.T) {
	if err := CheckChatCommands([]string{"/clear", "/quit", "/image"}); err != nil {
		t.Errorf("real commands: %v", err)
	}
	if err := CheckChatCommands(nil); err != nil {
		t.Errorf("no list: %v", err)
	}
	for _, bad := range []string{"clear", "/c", "/nonsense", ""} {
		if err := CheckChatCommands([]string{"/clear", bad}); err == nil || !strings.Contains(err.Error(), `"`+bad+`"`) {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
}

// The first screen a chat-only product shows is the conversation starting up,
// so it has to carry the product's name.
func TestStartupScreenNamesTheRunningProduct(t *testing.T) {
	if got := (conversationModel{}).startupTitle(); got != "Starting Obey Voice" {
		t.Fatalf("Obey Voice's start-up title = %q", got)
	}
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora"})
	if got := (conversationModel{}).startupTitle(); got != "Starting Nora" {
		t.Errorf("start-up title = %q", got)
	}
}
