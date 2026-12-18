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
	for _, words := range []string{"Santa, are you there?", "@santa hi", "@nobody hi", "Jarvis", "Santa"} {
		got, err := f.selector.Route(t.Context(), words, false)
		if err != nil || got.Envelope.PersonaID != before || got.Request != words || got.LocalReply != "" {
			t.Errorf("%q: admission = %+v, err %v", words, got, err)
		}
	}
}
