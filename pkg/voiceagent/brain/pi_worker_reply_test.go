package brain

import (
	"strings"
	"testing"

	"github.com/Obedience-Corp/pi-go-sdk/pkg/pi"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
)

// A worker's reply to a pi persona is recorded with its pictures, and a
// resumed pi session is told about it on the next request.
func TestPiRecordsAWorkerReplyWithItsPictures(t *testing.T) {
	c := &fakePiClient{streamScripts: []piStreamScript{{events: []pi.Event{piSessionHeader("psess-1"), piTextDelta("Sure.")}}, {events: []pi.Event{piSessionHeader("psess-1"), piTextDelta("Glad.")}}}}
	p := newTestPiBrain(c)
	collectStream(t, mustPiStream(t, p, "Draw me a fox."))
	identity := TurnIdentity{PersonaID: "tim", PersonaDisplayName: "Tim", ResponseID: "r2"}
	if err := p.AppendAssistantResponseWithIdentity("Here is the fox.", identity); err != nil {
		t.Fatal(err)
	}
	refs := []chatmedia.Ref{{ID: "fox"}}
	if err := p.SetReplyMedia("Here is the fox.", refs); err != nil {
		t.Fatal(err)
	}
	last := p.History()[len(p.History())-1]
	if last.ResponseID != "r2" || len(last.Attachments) != 1 || last.Attachments[0].ID != "fox" {
		t.Fatalf("worker reply = %+v", last)
	}
	collectStream(t, mustPiStream(t, p, "Nice."))
	if len(c.streamPrompts) != 2 || !strings.Contains(c.streamPrompts[1], "Here is the fox.") {
		t.Fatalf("resumed request did not carry the worker reply: %q", c.streamPrompts)
	}
}
