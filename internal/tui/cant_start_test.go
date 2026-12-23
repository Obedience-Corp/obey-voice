package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/discovery"
	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func notReady(reason brain.NotReadyReason, provider, model string) error {
	return fmt.Errorf("init brain: %w", &brain.NotReadyError{Reason: reason, Provider: provider, Model: model,
		Host: "http://localhost:11434", Err: errors.New("raw reason")})
}

// failStart runs a start whose build fails with err, and returns the app. It
// checks that the app goes on.
func failStart(t *testing.T, app App, start startPipelineMsg) App {
	t.Helper()
	model, _ := app.Update(start)
	app = model.(App)
	model, cmd := app.Update(buildRuntime(app.builder, app.runCtx, app.progress, app.slot, start.sessionID, start.personaID)())
	app = model.(App)
	if cmd != nil {
		if _, quit := cmd().(tea.QuitMsg); quit {
			t.Fatal("a failed start quits")
		}
	}
	if app.quitting || app.fatalErr != nil {
		t.Fatalf("a failed start ends the app: quitting=%v err=%v", app.quitting, app.fatalErr)
	}
	return app
}

func TestAFailedStartStaysInTheAppAndCanBeTriedAgain(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	fail := true
	var sessions []string
	app := wiredApp(func(_ context.Context, _ BuildProgress, sessionID, _ string) (*ConversationRuntime, error) {
		sessions = append(sessions, sessionID)
		if fail {
			// Resumed from the command line: only the builder knows which.
			return nil, &BuildError{Err: errors.New("the disk is full"), SessionID: "saved-1"}
		}
		return fakeRuntime(), nil
	})
	app = failStart(t, app, startPipelineMsg{personaID: "obey", personaName: "Obey"})
	view := app.View()
	if app.screen != screenCantStart || !strings.Contains(view, "The disk is full") || !strings.Contains(view, "Can't start Obey yet") {
		t.Fatalf("screen %v:\n%s", app.screen, view)
	}

	fail = false
	model, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = model.(App)
	start, ok := cmd().(startPipelineMsg)
	if !ok || start.sessionID != "saved-1" || start.personaID != "obey" {
		t.Fatalf("try again starts %+v", start)
	}
	model, _ = app.Update(start)
	app = model.(App)
	model, _ = app.Update(buildRuntime(app.builder, app.runCtx, app.progress, app.slot, start.sessionID, start.personaID)())
	app = model.(App)
	if app.screen != screenConversation || app.runtime == nil || sessions[1] != "saved-1" {
		t.Fatalf("after trying again: screen %v, runtime %v, sessions %v", app.screen, app.runtime, sessions)
	}
}

func TestAFailedStartGoesBackToTheMenu(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	app := wiredApp(func(context.Context, BuildProgress, string, string) (*ConversationRuntime, error) {
		return nil, errors.New("no")
	})
	app = failStart(t, app, startPipelineMsg{})
	_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	model, _ := app.Update(cmd())
	if app = model.(App); app.screen != screenLauncher || app.quitting {
		t.Fatalf("esc leaves screen %v, quitting %v", app.screen, app.quitting)
	}
}

func TestCantStartOffersWhatFixesIt(t *testing.T) {
	big := discovery.ChatModel{Name: "big", Size: 40e9, Fit: discovery.FitNo}
	small := discovery.ChatModel{Name: "small", Size: 4e9, Fit: discovery.FitYes}
	cloud := discovery.ChatModel{Name: "cloud", Hosted: true}
	for _, tc := range []struct {
		name          string
		failed        *BuildError
		at            string
		shows, hidden []string
	}{
		{"several models", &BuildError{Err: notReady(brain.NoModel, "ollama", ""), Models: []discovery.ChatModel{big, small, cloud}},
			"model small", []string{"Choose the model", "big", "may be too big", "4.0 GB · fits in memory", "runs on a service"}, []string{"Edit this persona"}},
		{"none fits", &BuildError{Err: notReady(brain.NoModel, "ollama", ""), Models: []discovery.ChatModel{big, cloud}},
			"model big", nil, nil},
		{"only a hosted model", &BuildError{Err: notReady(brain.NoModel, "ollama", ""), Models: []discovery.ChatModel{cloud}},
			"retry", []string{"cloud"}, nil},
		{"no suitable model", &BuildError{Err: notReady(brain.NoModel, "ollama", "")},
			"retry", []string{"none of its models", "Open Ollama's list of models"}, nil},
		{"model not installed", &BuildError{Err: notReady(brain.ModelMissing, "ollama", "gone"), Models: []discovery.ChatModel{small}},
			"model small", []string{"gone is not in Ollama", "ollama pull gone"}, nil},
		{"persona names the model", &BuildError{Err: notReady(brain.ModelMissing, "ollama", "gone"), Models: []discovery.ChatModel{small}, PersonaID: "jarvis", PinsBrain: true},
			"retry", []string{"Edit this persona"}, []string{"small", "Change what answers you"}},
		{"ollama off", &BuildError{Err: notReady(brain.Unreachable, "ollama", "")},
			"retry", []string{"not running, or not installed", "Open Ollama's download page"}, nil},
		{"program missing", &BuildError{Err: notReady(brain.ProgramMissing, "claude", "")},
			"retry", []string{"Claude CLI is not installed", "Change what answers you"}, []string{"Ollama's"}},
		{"voice", &BuildError{Err: &config.SpeechNotReadyError{Err: errors.New("no server")}, PersonaID: "obey"},
			"kokoro", []string{"voice could not be set up", "Use a Kokoro voice"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newCantStart(tc.failed, startPipelineMsg{}, nil)
			m.width, m.height = 100, 40
			if m.at != tc.at {
				t.Errorf("cursor on %q, want %q", m.at, tc.at)
			}
			view := m.View()
			for _, want := range tc.shows {
				if !strings.Contains(view, want) {
					t.Errorf("missing %q", want)
				}
			}
			for _, not := range tc.hidden {
				if strings.Contains(view, not) {
					t.Errorf("shows %q", not)
				}
			}
			if t.Failed() {
				t.Log(view)
			}
		})
	}
}

func TestChoosingAModelSavesItAndStarts(t *testing.T) {
	failed := &BuildError{Err: notReady(brain.NoModel, "ollama", ""), Models: []discovery.ChatModel{{Name: "small"}, {Name: "tiny"}}}
	m := newCantStart(failed, startPipelineMsg{personaID: "obey"}, nil)
	saved := ""
	m.saveModel = func(model string) error { saved = model; return nil }
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if start, ok := cmd().(startPipelineMsg); saved != "tiny" || !ok || start.personaID != "obey" {
		t.Fatalf("saved %q, then %+v", saved, start)
	}
	m.saveModel = func(string) error { return errors.New("read-only") }
	if m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil || !strings.Contains(m.View(), "read-only") {
		t.Fatalf("a failed save goes on:\n%s", m.View())
	}
}

func TestCantStartOpensThePersonaAtFault(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	if err := persona.SeedBuiltins(&config.Config{}); err != nil {
		t.Fatal(err)
	}
	app := wiredApp(func(context.Context, BuildProgress, string, string) (*ConversationRuntime, error) {
		return nil, &BuildError{Err: notReady(brain.ModelMissing, "ollama", "gone"), PersonaID: "jarvis", PinsBrain: true}
	})
	app = failStart(t, app, startPipelineMsg{personaID: "jarvis"})
	model, _ := app.Update(editStartPersonaMsg{"jarvis"})
	app = model.(App)
	if app.screen != screenPersonas || app.personas.editID != "jarvis" || app.personas.returnScreen != screenCantStart {
		t.Fatalf("screen %v editing %q, back to %v", app.screen, app.personas.editID, app.personas.returnScreen)
	}
}

// Ollama started after the app must show up without a restart.
func TestSettingsFindsAnOllamaStartedAfterLaunch(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	was := discoverProviderModels
	discoverProviderModels = func(_ context.Context, _ *config.Config, name string) discovery.ProviderInfo {
		return discovery.ProviderInfo{Name: name, Available: true, Models: []string{"small"}}
	}
	t.Cleanup(func() { discoverProviderModels = was })
	app := newApp(&config.Config{BrainProvider: "ollama"}, []discovery.ProviderInfo{{Name: "ollama"}}, nil)

	model, cmd := app.onSwitchScreen(switchScreenMsg(screenSettings))
	app = model.(App)
	for _, msg := range flattenCmd(cmd) {
		if found, ok := msg.(ollamaRecheckedMsg); ok {
			model, _ = app.Update(found)
			app = model.(App)
		}
	}
	if !app.providers[0].Available || !slices.Contains(app.settings.modelItems, "small") {
		t.Fatalf("providers %+v, models offered %v", app.providers, app.settings.modelItems)
	}
}
