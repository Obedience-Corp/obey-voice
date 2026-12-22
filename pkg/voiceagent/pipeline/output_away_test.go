package pipeline

import (
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

func TestOutputAwayKeepsWhatThePersonChose(t *testing.T) {
	sink := &recordingSink{}
	p := &Pipeline{Player: sink, Events: events.NewBus()}
	p.SetOutputAway(true)
	if !p.OutputMuted() {
		t.Fatal("a conversation with nobody to speak to speaks")
	}
	p.SetOutputMuted(true)
	p.SetOutputAway(false)
	if !p.OutputMuted() {
		t.Fatal("the device coming back unmuted what the person had muted")
	}
	p.SetOutputMuted(false)
	if p.OutputMuted() {
		t.Fatal("still muted")
	}
}
