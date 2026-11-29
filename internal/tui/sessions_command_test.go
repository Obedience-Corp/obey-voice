package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/session"
)

// /sessions leaves the conversation the way /menu does, saved and drained,
// and lands on the saved conversations instead of the launcher.
func TestSessionsCommandLeavesChatForTheSavedConversations(t *testing.T) {
	for _, input := range []string{"/sessions", "/history"} {
		conv, _ := startedConversation(t, &fakeTurnRunner{}, false)
		conv.sessionID = "the-one-left"
		conv, cmd := typeAndEnter(conv, input)
		if cmd == nil {
			t.Fatalf("%s did not leave chat", input)
		}
		msg, ok := cmd().(returnToMenuMsg)
		if !ok || !msg.sessions {
			t.Fatalf("%s: message = %#v, want a return to the saved conversations", input, msg)
		}
		app := App{screen: screenConversation, conversation: conv}
		model, wait := app.Update(msg)
		app = model.(App)
		if !app.returnToMenu || app.quitting || wait == nil {
			t.Fatalf("%s did not start the save", input)
		}
		// Not the launcher, even while the save is in progress.
		if app.screen != screenSessions || app.leftSessionID != "the-one-left" || app.sessions.message != "Saving conversation…" {
			t.Fatalf("%s: screen=%v left=%q message=%q", input, app.screen, app.leftSessionID, app.sessions.message)
		}
	}
	// /menu still goes to the launcher.
	conv, _ := startedConversation(t, &fakeTurnRunner{}, false)
	_, cmd := typeAndEnter(conv, "/menu")
	if msg, ok := cmd().(returnToMenuMsg); !ok || msg.sessions {
		t.Fatalf("/menu: %#v", cmd())
	}
}

// The whole trip in one program: leave a conversation, find it in the list
// with the earlier ones, and pick one to continue.
func TestSessionsCommandListsTheConversationJustLeft(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	earlier := session.New("ollama", "test")
	if err := earlier.Save([]brain.Turn{{Role: "user", Content: "An earlier chat"}, {Role: "assistant", Content: "Yes"}}); err != nil {
		t.Fatal(err)
	}
	err := runPrograms(&config.Config{}, nil, nil, true, func(app App) (tea.Model, error) {
		current := session.New("ollama", "test")
		app.runtime = &ConversationRuntime{Cleanup: func() {
			if err := current.Save([]brain.Turn{{Role: "user", Content: "This chat"}, {Role: "assistant", Content: "Saved"}}); err != nil {
				t.Error(err)
			}
		}}
		app.slot.store(app.runtime)
		app.conversation.sessionID = current.ID

		model, _ := app.Update(returnToMenuMsg{sessions: true})
		app = model.(App)
		<-app.menuDone
		model, _ = app.Update(menuReadyMsg{done: app.menuDone})
		app = model.(App)

		if app.screen != screenSessions || app.quitting {
			t.Fatalf("after the save: screen=%v quitting=%v", app.screen, app.quitting)
		}
		if !app.sessions.fromConversation || app.sessions.leftSessionID != current.ID {
			t.Fatalf("the list does not know where it was opened from: %+v", app.sessions.leftSessionID)
		}
		var ids []string
		for _, saved := range app.sessions.sessions {
			ids = append(ids, saved.ID)
		}
		if len(ids) != 2 {
			t.Fatalf("listed %q, want the conversation just left and the earlier one", ids)
		}
		// Picking one continues it.
		for i, saved := range app.sessions.sessions {
			if saved.ID == earlier.ID {
				app.sessions.cursor = i
			}
		}
		sessions, pick := app.sessions.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if start, ok := pick().(startPipelineMsg); !ok || start.sessionID != earlier.ID {
			t.Fatalf("enter = %#v, want the earlier conversation continued", pick())
		}
		app.sessions = sessions
		model, _ = app.Update(quitMsg{})
		return model, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Backing out of the list. With a launcher, that is where it goes. A product
// that opens straight into the conversation has none, so it goes back into
// the conversation that was left, or a new one if that no longer exists.
func TestBackingOutOfSessionsReturnsToAConversationWhenThereIsNoLauncher(t *testing.T) {
	saved := []session.Session{{ID: "left", Turns: []brain.Turn{{Role: "user", Content: "x"}}}, {ID: "other", Turns: []brain.Turn{{Role: "user", Content: "y"}}}}
	list := func(from bool, left string) sessionsModel {
		m := newSessions(saved)
		m.fromConversation, m.leftSessionID = from, left
		return m
	}
	if msg := list(true, "left").back(); msg != switchScreenMsg(screenLauncher) {
		t.Fatalf("Obey Voice has a launcher to go back to: %#v", msg)
	}

	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora", ChatOnly: true})
	if msg := list(true, "left").back(); msg != (startPipelineMsg{sessionID: "left"}) {
		t.Errorf("back = %#v, want the conversation that was left", msg)
	}
	for why, left := range map[string]string{"never saved": "", "deleted from the list": "gone"} {
		if msg := list(true, left).back(); msg != (startPipelineMsg{}) {
			t.Errorf("%s: back = %#v, want a new conversation", why, msg)
		}
	}
	// Escape is what calls it.
	m, cmd := list(true, "left").Update(tea.KeyMsg{Type: tea.KeyEsc})
	if cmd == nil || cmd() != (startPipelineMsg{sessionID: "left"}) || m.viewing != nil {
		t.Errorf("esc did not go back to the conversation")
	}
}
