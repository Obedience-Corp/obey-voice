package tui

import (
	"context"
	"sync"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio/playback"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// soundElsewhereReason is why this computer's devices cannot be chosen, where
// the person is at another one.
const soundElsewhereReason = "Sound is on the computer you are connecting from. Choose its devices in the settings there"

// connectedSpeaker is the speaker of the device the person is at, where the
// conversation is on another computer.
var connectedSpeaker audio.Engine

// PreviewThrough has voice previews come out of speaker, which stays the
// caller's to close. Call it before the app runs.
func PreviewThrough(speaker audio.Engine) { connectedSpeaker = speaker }

// soundElsewhere is whether this process must leave this computer's devices
// alone. A variable for tests: devices are turned off for good.
var soundElsewhere = func() bool { return audio.DevicesOff() != nil }

func newPreviewPlayer(cfg *config.Config) audio.Engine {
	if connectedSpeaker != nil {
		return &borrowedSpeaker{to: connectedSpeaker}
	}
	if cfg == nil {
		return playback.NewPlayer()
	}
	player := playback.NewPlayerWithDevice(cfg.OutputDevice)
	player.SetVolume(config.PlaybackVolumeOf(cfg))
	return player
}

// borrowedSpeaker plays previews on a speaker the conversation uses too:
// stopping them stops nothing else.
type borrowedSpeaker struct {
	to audio.Engine

	mu     sync.Mutex
	cancel context.CancelFunc
}

func (b *borrowedSpeaker) PlayStream(ctx context.Context, stream *audio.PCMStream) (*audio.Playback, error) {
	ctx, cancel := context.WithCancel(ctx)
	b.mu.Lock()
	if b.cancel != nil {
		b.cancel()
	}
	b.cancel = cancel
	b.mu.Unlock()
	return b.to.PlayStream(ctx, stream)
}

func (b *borrowedSpeaker) Stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cancel != nil {
		b.cancel()
		b.cancel = nil
	}
}

func (b *borrowedSpeaker) IsPlaying() bool        { return b.to.IsPlaying() }
func (b *borrowedSpeaker) SetVolume(gain float64) { playback.ApplyEngineVolume(b.to, gain) }
func (b *borrowedSpeaker) Close() error           { b.Stop(); return nil }
