package pipeline

import (
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// A worker started by a persona on pi returns a picture; its reply is recorded
// with the picture instead of failing and being retried on every commit.
func TestWorkerPictureReplyIsRecordedForAPiPersona(t *testing.T) {
	pi := &brain.PiBrain{}
	p := &Pipeline{Brain: pi, Events: events.NewBus(), Agency: &Agency{}}
	var failed []events.Error
	events.Subscribe(p.Events, func(e events.Error) { failed = append(failed, e) })
	ref := chatmedia.Ref{ID: "fox"}
	p.Agency.workerReplies = []workerReply{{
		workerOrigin: workerOrigin{Envelope: events.ResponseEnvelope{PersonaID: "tim", DisplayName: "Tim", ResponseID: "r1"}},
		Text:         "Here is the fox.",
		Attachments:  []chatmedia.Ref{ref},
	}}
	if err := p.commitWorkerReplies(); err != nil {
		t.Fatal(err)
	}
	turns := pi.History()
	if len(turns) != 1 || turns[0].PersonaID != "tim" || len(turns[0].Attachments) != 1 || turns[0].Attachments[0] != ref {
		t.Fatalf("history = %+v", turns)
	}
	if p.hasWorkerReplies() || len(failed) != 0 {
		t.Fatalf("reply left queued or failed: queued=%v errors=%+v", p.hasWorkerReplies(), failed)
	}
}
