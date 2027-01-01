package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	tea "github.com/charmbracelet/bubbletea"
)

func memberProfiles() []*persona.Profile {
	return []*persona.Profile{
		{ID: "obey", DisplayName: "Obey"}, {ID: "ada", DisplayName: "Ada"},
		{ID: "milo", DisplayName: "Milo"}, {ID: "old", DisplayName: "Old", Inactive: true},
	}
}

// membersApp is a conversation Obey answers, with its Personas screen open.
func membersApp(t *testing.T, set func(context.Context, []string) error) (App, *discussion.Settings) {
	t.Helper()
	config.SetConfigDirForTest(t, t.TempDir())
	saved := discussion.DefaultSettings()
	rt := &ConversationRuntime{PersonaID: "obey", Participation: func() discussion.Settings { return saved.Clone() }}
	rt.SetMembers = func(ctx context.Context, ids []string) error {
		if set != nil {
			if err := set(ctx, ids); err != nil {
				return err
			}
		}
		saved.Members = ids
		return nil
	}
	app := App{cfg: &config.Config{}, screen: screenConversation, width: 110, height: 35, runtime: rt}
	app.conversation = newConversation("Obey")
	app.conversation.configureSelection(rt)
	app.conversation.selection = events.PersonaSelection{PersonaID: "obey"}
	model, _ := app.Update(switchScreenMsg(screenPersonas))
	app = model.(App)
	app.personas.items = memberProfiles()
	return app, &saved
}

func pressMembers(app App, key string) (App, tea.Cmd) {
	msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	if key == " " {
		msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(key)}
	}
	model, cmd := app.Update(msg)
	return model.(App), cmd
}

func finishSave(t *testing.T, app App, cmd tea.Cmd) App {
	t.Helper()
	if cmd == nil {
		t.Fatal("nothing was saved")
	}
	model, _ := app.Update(cmd())
	return model.(App)
}

func TestPersonasChooseWhoIsInTheConversation(t *testing.T) {
	app, saved := membersApp(t, nil)
	app.personas.cursor = 2
	app, cmd := pressMembers(app, " ")
	view := stripANSI(app.View())
	for _, want := range []string{"✓ Obey", "● Ada", "○ Milo", "Milo is out of this conversation", "space in/out"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q before the change is saved:\n%s", want, view)
		}
	}
	app = finishSave(t, app, cmd)
	if !slices.Equal(saved.Members, []string{"obey", "ada"}) {
		t.Fatalf("saved = %v", saved.Members)
	}
	app, cmd = pressMembers(app, " ")
	app = finishSave(t, app, cmd)
	if saved.Members != nil {
		t.Fatalf("with everyone back in, one created later must be in too: %v", saved.Members)
	}
	app, cmd = pressMembers(app, "a")
	app = finishSave(t, app, cmd)
	if !slices.Equal(saved.Members, []string{"obey"}) {
		t.Fatalf("only the one answering = %v", saved.Members)
	}
	app, cmd = pressMembers(app, "a")
	finishSave(t, app, cmd)
	if saved.Members != nil {
		t.Fatalf("everyone = %v", saved.Members)
	}
}

func TestPersonasKeepTheOneAnsweringAndRefuseInactive(t *testing.T) {
	app, _ := membersApp(t, func(context.Context, []string) error { t.Error("must not save"); return nil })
	for cursor, want := range map[int]string{0: "Obey is the one answering", 3: "Old is inactive"} {
		app.personas.cursor = cursor
		next, cmd := pressMembers(app, " ")
		if cmd != nil || !strings.Contains(next.personas.message, want) {
			t.Fatalf("row %d: %q", cursor, next.personas.message)
		}
	}
}

func TestQuickMemberChangesEndOnTheLastOne(t *testing.T) {
	app, saved := membersApp(t, nil)
	app.personas.cursor = 1
	app, first := pressMembers(app, " ")
	app.personas.cursor = 2
	app, second := pressMembers(app, " ")
	app = finishSave(t, app, second)
	finishSave(t, app, first)
	if !slices.Equal(saved.Members, []string{"obey"}) {
		t.Fatalf("saved = %v", saved.Members)
	}
}

func TestFailedMemberChangeIsTakenBack(t *testing.T) {
	app, _ := membersApp(t, func(context.Context, []string) error { return errors.New("disk full") })
	app.personas.cursor = 2
	app, cmd := pressMembers(app, " ")
	app = finishSave(t, app, cmd)
	view := stripANSI(app.View())
	if !strings.Contains(view, "● Milo") || !strings.Contains(view, "disk full") {
		t.Fatalf("view:\n%s", view)
	}
}

func TestPersonasFromTheMenuChooseWhoIsInNewConversations(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	cfg := &config.Config{ActivePersona: "obey"}
	m := newPersonas(cfg)
	m.width, m.height, m.items, m.cursor = 110, 30, memberProfiles(), 2
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	if view := stripANSI(m.View()); !strings.Contains(view, "○ Milo") || !strings.Contains(view, "new conversations") {
		t.Fatalf("view:\n%s", view)
	}
	loaded, err := config.LoadRaw()
	if err != nil || !slices.Equal(loaded.ConversationMembers, []string{"obey", "ada"}) {
		t.Fatalf("saved = %v, %v", loaded.ConversationMembers, err)
	}
	m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	if loaded, err = config.LoadRaw(); err != nil || len(loaded.ConversationMembers) != 0 {
		t.Fatalf("everyone = %v, %v", loaded.ConversationMembers, err)
	}
}

func TestMentionsOfferOnlyWhoIsInTheConversation(t *testing.T) {
	m := mentionConversation(t)
	m.members = &conversationMembers{current: func() discussion.Settings { return discussion.Settings{Members: []string{"jarvis"}} }}
	m.selection.PersonaID = "uncle-fu"
	setMentionDraft(&m, "@")
	view := stripANSI(m.View())
	if strings.Contains(view, "@joker") || !strings.Contains(view, "@jarvis") || !strings.Contains(view, "@uncle-fu") {
		t.Fatalf("palette:\n%s", view)
	}
}

func TestDesktopMemberIDs(t *testing.T) {
	if got := desktopMemberIDs("all"); got != nil {
		t.Fatalf("all = %v", got)
	}
	if got := desktopMemberIDs("obey, ada,"); !slices.Equal(got, []string{"obey", "ada"}) {
		t.Fatalf("list = %v", got)
	}
}
