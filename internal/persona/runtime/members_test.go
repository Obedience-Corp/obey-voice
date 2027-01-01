package personaruntime

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/admission"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/summon"
)

func membersFixture(t *testing.T, members ...string) *selectorTestFixture {
	t.Helper()
	f := newSelectorTestFixture(t, testProfile("obey", "Obey", "obey"), testProfile("ada", "Ada", "ada"), testProfile("milo", "Milo Grant", "milo"))
	t.Cleanup(func() { f.close(t) })
	f.selector.opts.PersistParticipation = func(settings discussion.Settings) error { return f.store.SaveParticipation(f.session, settings) }
	if members != nil {
		if err := f.selector.SetMembers(t.Context(), members); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestPersonaOutsideTheConversationIsAddressedByNobody(t *testing.T) {
	f := membersFixture(t, "obey", "ada")
	var heard []brain.AddressRequest
	f.selector.opts.AddressResolver = addressResolverFunc(func(_ context.Context, r brain.AddressRequest) (brain.Addressee, error) {
		heard = append(heard, r)
		return brain.Addressee{Kind: "none"}, nil
	})
	for _, input := range []string{"Milo, hello", "Hey Milo", "Milo Grant, what do you think?", "I had lunch with Milo."} {
		got, err := f.selector.Route(t.Context(), input, false)
		if err != nil || got.Envelope.PersonaID != "obey" || got.Request != input || got.LocalReply != "" {
			t.Fatalf("Route(%q) = %+v, %v", input, got, err)
		}
		if f.selector.NamesOtherPersona(input) {
			t.Fatalf("%q names another persona", input)
		}
	}
	for _, reply := range []string{"Milo, what do you think?", "@Milo what do you think?", "Thanks, @milo."} {
		if _, ok, err := f.selector.RouteHandoff(t.Context(), brain.Turn{Role: "assistant", PersonaID: "obey", Content: reply}, nil); ok || err != nil {
			t.Fatalf("RouteHandoff(%q) = %v, %v", reply, ok, err)
		}
	}
	if len(heard) != 0 {
		t.Fatalf("a name outside the conversation was classified: %+v", heard)
	}
	proposal, ok, err := f.selector.RouteHandoff(t.Context(), brain.Turn{Role: "assistant", PersonaID: "obey", Content: "@Milo and @Ada, your view?"}, nil)
	if err != nil || !ok || proposal.PersonaID != "ada" || len(proposal.Invited) != 0 {
		t.Fatalf("handoff to a member = %+v, %v, %v", proposal, ok, err)
	}
}

func TestExplicitSwitchOutsideTheConversationSaysSo(t *testing.T) {
	f := membersFixture(t, "obey", "ada")
	for _, input := range []string{"@milo hello", "Switch to Milo", "switch to Milo Grant.", "Switch to Milo, please"} {
		_, err := f.selector.Route(t.Context(), input, false)
		var absent *summon.AbsentTargetError
		if !errors.As(err, &absent) || !strings.Contains(err.Error(), "Milo Grant is not in this conversation") {
			t.Fatalf("Route(%q) error = %v", input, err)
		}
	}
	if got := f.selector.Snapshot().PersonaID; got != "obey" {
		t.Fatalf("a refused switch selected %q", got)
	}
	if got, err := f.selector.Route(t.Context(), "Ada, hello", false); err != nil || got.Envelope.PersonaID != "ada" {
		t.Fatalf("member = %+v, %v", got, err)
	}
}

func TestChoosingAPersonaBringsThemIn(t *testing.T) {
	f := membersFixture(t, "obey", "ada")
	if _, err := f.selector.Choose(t.Context(), "milo"); err != nil {
		t.Fatal(err)
	}
	saved, err := f.store.Load(f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"obey", "ada", "milo"}; !slices.Equal(f.selector.Participation().Members, want) || !slices.Equal(saved.Participation.Members, want) {
		t.Fatalf("members = %v, saved %v", f.selector.Participation().Members, saved.Participation.Members)
	}
	if _, err := f.selector.Choose(t.Context(), "nobody"); err == nil {
		t.Fatal("an unknown persona was chosen")
	}
	if slices.Contains(f.selector.Participation().Members, "nobody") {
		t.Fatal("a failed choice joined the conversation")
	}
}

func TestEveryoneStaysInUntilSomebodyIsChosen(t *testing.T) {
	f := membersFixture(t)
	if f.selector.Participation().Members != nil {
		t.Fatal("a new conversation must have every persona")
	}
	if _, err := f.selector.Choose(t.Context(), "milo"); err != nil {
		t.Fatal(err)
	}
	if f.selector.Participation().Members != nil || f.session.Participation != nil {
		t.Fatal("choosing who answers narrowed the conversation")
	}
}

func TestSetMembersKeepsTheOneAnsweringAndDropsTheDeleted(t *testing.T) {
	f := membersFixture(t, "ada", "milo")
	if want := []string{"ada", "milo", "obey"}; !slices.Equal(f.selector.Participation().Members, want) {
		t.Fatalf("members = %v", f.selector.Participation().Members)
	}
	disabled := testProfile("ada", "Ada", "ada")
	disabled.Inactive = true
	writeTestProfile(t, f.catalog.Dir, disabled)
	if err := f.selector.SetMembers(t.Context(), []string{"ada"}); err != nil {
		t.Fatalf("a member disabled since must not block a change: %v", err)
	}
	before := f.selector.Participation().Members
	writeTestProfile(t, f.catalog.Dir, func() persona.Profile { p := testProfile("milo", "Milo Grant", "milo"); p.Inactive = true; return p }())
	for _, members := range [][]string{{"missing"}, {"milo"}} {
		if err := f.selector.SetMembers(t.Context(), members); err == nil {
			t.Fatalf("SetMembers(%v) was accepted", members)
		}
	}
	if !slices.Equal(f.selector.Participation().Members, before) {
		t.Fatal("a refused change was applied")
	}
	if err := f.selector.SetMembers(t.Context(), nil); err != nil || f.selector.Participation().Members != nil {
		t.Fatalf("everyone = %v, %v", f.selector.Participation().Members, err)
	}
}

func TestMembersNeedNoGroupParticipation(t *testing.T) {
	f := membersFixture(t)
	settings := f.selector.Participation()
	settings.Members = []string{"obey", "ada"}
	if err := f.selector.SetParticipation(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	settings.Mode = "open"
	if err := f.selector.SetParticipation(t.Context(), settings); err == nil {
		t.Fatal("open participation was accepted while group participation is off")
	}
}

func TestPersonaRemovedBeforeItsTurnIsNotAsked(t *testing.T) {
	f := membersFixture(t)
	proposal, ok, err := f.selector.RouteHandoff(t.Context(), brain.Turn{Role: "assistant", PersonaID: "obey", Content: "@Milo your view?"}, nil)
	if err != nil || !ok {
		t.Fatalf("handoff = %v, %v", ok, err)
	}
	if err := f.selector.SetMembers(t.Context(), []string{"ada"}); err != nil {
		t.Fatal(err)
	}
	if _, err := proposal.Commit(t.Context()); err == nil || f.selector.Snapshot().PersonaID != "obey" {
		t.Fatalf("commit = %v, answering %q", err, f.selector.Snapshot().PersonaID)
	}
}

func TestTimerOfAPersonaOutsideIsAnsweredByTheOneInIt(t *testing.T) {
	f := membersFixture(t, "ada")
	got, err := f.selector.Route(admission.WithPersona(t.Context(), "milo"), "The kettle is done.", false)
	if err != nil || got.Envelope.PersonaID != "obey" {
		t.Fatalf("timer = %+v, %v", got, err)
	}
}

func TestNewConversationStartsWithTheDefaultMembers(t *testing.T) {
	f := membersFixture(t)
	f.selector.opts.Base.ConversationMembers = []string{"ada", " ada ", ""}
	if err := f.selector.RestoreParticipation(nil, "milo"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ada", "milo"}; !slices.Equal(f.selector.Participation().Members, want) {
		t.Fatalf("members = %v", f.selector.Participation().Members)
	}
	saved := discussion.DefaultSettings()
	if err := f.selector.RestoreParticipation(&saved, "milo"); err != nil || f.selector.Participation().Members != nil {
		t.Fatalf("a saved choice was replaced: %v, %v", f.selector.Participation().Members, err)
	}
	f.selector.opts.Base.CustomAgent = true
	if err := f.selector.RestoreParticipation(nil, "milo"); err != nil || f.selector.Participation().Members != nil {
		t.Fatalf("custom agent = %v, %v", f.selector.Participation().Members, err)
	}
}
