package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/discovery"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func TestModelNamesMatchWholeNamesOnly(t *testing.T) {
	models := []string{"qwen3:14b", "mimo-v2.6:latest", "lfm3"}
	for name, want := range map[string]string{
		"mimo-v2.6":        "mimo-v2.6:latest",
		"MIMO-V2.6:latest": "mimo-v2.6:latest",
		"lfm3:latest":      "lfm3",
		"qwen3:14b":        "qwen3:14b",
		"qwen3":            "", // never by prefix
		"mimo":             "",
		"":                 "",
	} {
		got, ok := matchModel(models, name)
		if got != want || ok != (want != "") {
			t.Errorf("matchModel(%q) = %q, %v; want %q", name, got, ok, want)
		}
	}
}

// modelConversation is a started conversation on Ollama's model "alpha",
// with a provider that lists alpha, beta and beta:14b.
func modelConversation(t *testing.T) conversationModel {
	t.Helper()
	config.SetConfigDirForTest(t, t.TempDir())
	old := discoverProviderModels
	discoverProviderModels = func(context.Context, *config.Config, string) discovery.ProviderInfo {
		return discovery.ProviderInfo{Name: "ollama", Available: true, Models: []string{"alpha", "beta", "beta:14b"}}
	}
	t.Cleanup(func() { discoverProviderModels = old })
	m, _ := startedConversation(t, &fakeTurnRunner{}, false)
	m.cfg = &config.Config{BrainProvider: "ollama", OllamaModel: "alpha:latest"}
	return m
}

// runModel runs /model with arg through to its result.
func runModel(t *testing.T, m conversationModel, arg string) (conversationModel, tea.Msg) {
	t.Helper()
	list := m.modelCommand(arg)
	if list == nil {
		return m, nil
	}
	done := m.onModelList(list().(modelListMsg))
	if done == nil {
		return m, nil
	}
	return m, done()
}

func TestModelCommandListsModelsAndMarksTheOneInUse(t *testing.T) {
	m, msg := runModel(t, modelConversation(t), "")
	if msg != nil {
		t.Fatalf("listing left the conversation: %#v", msg)
	}
	view := stripANSI(m.View())
	if !strings.Contains(view, "● alpha") || !strings.Contains(view, "beta:14b") || !strings.Contains(view, "/model <name>") {
		t.Fatalf("list not shown:\n%s", view)
	}
}

func TestModelCommandSavesTheModelAndRebuildsTheConversation(t *testing.T) {
	m, msg := runModel(t, modelConversation(t), "Beta:latest")
	if restart, ok := msg.(returnToMenuMsg); !ok || !restart.restart || restart.sessions {
		t.Fatalf("switching returned %#v, want a rebuild", msg)
	}
	if m.cfg.OllamaModel != "beta" {
		t.Fatalf("conversation settings hold %q", m.cfg.OllamaModel)
	}
	saved, err := config.LoadRaw()
	if err != nil || saved.OllamaModel != "beta" {
		t.Fatalf("saved model = %q, %v", saved.OllamaModel, err)
	}
}

func TestModelCommandRefusesWhatItCannotSwitchTo(t *testing.T) {
	for arg, want := range map[string]string{
		"gamma": `does not have "gamma"`,
		"alpha": "Already using alpha",
	} {
		m, msg := runModel(t, modelConversation(t), arg)
		if msg != nil {
			t.Fatalf("/model %s left the conversation: %#v", arg, msg)
		}
		if view := stripANSI(m.View()); !strings.Contains(view, want) || m.cfg.OllamaModel != "alpha:latest" {
			t.Fatalf("/model %s: model %q, view:\n%s", arg, m.cfg.OllamaModel, view)
		}
	}
}

// The rebuild continues the conversation that was left, without a stop at
// the menu or the saved conversations.
func TestRestartContinuesTheConversationThatWasLeft(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	err := runPrograms(&config.Config{}, nil, nil, true, func(app App) (tea.Model, error) {
		app.builder = func(context.Context, BuildProgress, string, string) (*ConversationRuntime, error) {
			return nil, context.Canceled
		}
		app.runtime = &ConversationRuntime{Cleanup: func() {}}
		app.slot.store(app.runtime)
		app.conversation.sessionID = "the-one-left"

		model, _ := app.Update(returnToMenuMsg{restart: true})
		app = model.(App)
		if app.screen != screenConversation || !app.conversation.startingUp() {
			t.Fatalf("during the save: screen=%v starting=%v", app.screen, app.conversation.startingUp())
		}
		<-app.menuDone
		model, _ = app.Update(menuReadyMsg{done: app.menuDone})
		app = model.(App)
		if app.screen != screenConversation || app.startingSessionID != "the-one-left" || !app.conversation.startingUp() || app.returnToMenu {
			t.Fatalf("after the save: screen=%v session=%q starting=%v", app.screen, app.startingSessionID, app.conversation.startingUp())
		}
		model, _ = app.Update(quitMsg{})
		return model, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
