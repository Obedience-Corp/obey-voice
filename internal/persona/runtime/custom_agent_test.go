package personaruntime

import "testing"

func TestCustomAgentConversationHasNoOtherPersonas(t *testing.T) {
	f := newSelectorTestFixture(t, testProfile("jarvis", "Jarvis", "jarvis"), testProfile("santa", "Santa", "samantha"))
	defer f.close(t)
	f.selector.opts.Base.CustomAgent = true
	before := f.selector.Snapshot().PersonaID
	_, participants, err := f.selector.conversationRoster()
	if err != nil || len(participants) != 1 {
		t.Fatalf("participants = %+v, err %v", participants, err)
	}
	got, err := f.selector.Route(t.Context(), "Santa, are you there?", false)
	if err != nil || got.Envelope.PersonaID != before || got.Request != "Santa, are you there?" {
		t.Fatalf("admission = %+v, err %v", got, err)
	}
}
