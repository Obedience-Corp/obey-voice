package tui

import (
	"context"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func atAnotherComputer(t *testing.T) {
	t.Helper()
	before := soundElsewhere
	soundElsewhere = func() bool { return true }
	t.Cleanup(func() { soundElsewhere = before })
}

func TestDevicesAreNotChosenFromAnotherComputer(t *testing.T) {
	atAnotherComputer(t)
	m := newSettings(&config.Config{}, nil)
	rows := append(m.inputRows(), m.outputRows()...)
	for _, row := range rows {
		off := row.key == "input_device" || row.key == "output_device"
		if row.disabled != off || (off && row.reason != soundElsewhereReason) {
			t.Errorf("%s: disabled %v, %q", row.key, row.disabled, row.reason)
		}
	}
	// The device removes echo, or is not listened to while it speaks.
	if m.nameSummonWouldSelfTrigger() {
		t.Error("name summon is refused for the front end of a microphone that is not used")
	}
}

// speakerFake is the connected device's speaker.
type speakerFake struct {
	audio.Engine
	playing context.Context
	stopped bool
}

func (s *speakerFake) PlayStream(ctx context.Context, _ *audio.PCMStream) (*audio.Playback, error) {
	s.playing = ctx
	return nil, nil
}
func (s *speakerFake) Stop()        { s.stopped = true }
func (s *speakerFake) Close() error { s.stopped = true; return nil }

func TestPreviewsComeOutOfTheConnectedSpeaker(t *testing.T) {
	speaker := &speakerFake{}
	PreviewThrough(speaker)
	t.Cleanup(func() { PreviewThrough(nil) })
	player := newPreviewPlayer(&config.Config{})
	if _, err := player.PlayStream(t.Context(), nil); err != nil || speaker.playing == nil {
		t.Fatalf("the preview went elsewhere: %v", err)
	}
	_ = player.Close()
	if speaker.playing.Err() == nil {
		t.Error("closing the preview left it playing")
	}
	if speaker.stopped {
		t.Error("closing the preview stopped the conversation's speech")
	}
}
