package pipeline

import (
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/stt"
	"testing"
	"time"
)

type keepingCapture struct {
	resetCapture
	kept []time.Duration
}

func (c *keepingCapture) ResetKeeping(d time.Duration) { c.kept = append(c.kept, d) }

// A host that was not recognising speech learns, from a wake word, that
// someone started speaking a moment ago. The next turn has to start from
// that audio, not throw it away as a turn ordinarily does on its way in.
func TestListenFromStartsTheNextTurnFromEarlierAudio(t *testing.T) {
	capture := &keepingCapture{}
	p := &Pipeline{Capture: capture, STT: valueSessionProvider{session: valueSession{events: make(chan stt.Event)}}}
	if !p.ListenFrom(2500 * time.Millisecond) {
		t.Fatal("ListenFrom refused a capture that keeps audio")
	}
	if len(capture.kept) != 1 || capture.kept[0] != 2500*time.Millisecond {
		t.Fatalf("kept %v, want the newest 2.5s", capture.kept)
	}
	session, generation, err := p.startCaptureSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if n := capture.resets.Load(); n != 0 {
		t.Fatalf("the turn discarded the audio it was told to start from (%d resets)", n)
	}

	p.finishCaptureSession(session, generation, false)

	// The turn after it is an ordinary one again.
	if _, _, err := p.startCaptureSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := capture.resets.Load(); n != 1 {
		t.Fatalf("the following turn made %d resets, want 1", n)
	}
}

func TestListenFromNeedsACaptureThatKeepsAudio(t *testing.T) {
	plain := &resetCapture{}
	p := &Pipeline{Capture: plain}
	if p.ListenFrom(time.Second) {
		t.Fatal("ListenFrom claimed to keep audio a source does not hold")
	}
	if (&Pipeline{Capture: &keepingCapture{}}).ListenFrom(0) {
		t.Fatal("ListenFrom of nothing reported it kept audio")
	}
	if (&Pipeline{}).ListenFrom(time.Second) {
		t.Fatal("ListenFrom with no capture reported it kept audio")
	}
}
