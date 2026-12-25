//go:build !integration

package cmd

import (
	"context"
	"sync"

	"github.com/Obedience-Corp/obey-voice/internal/linksound"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio/playback"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// conversationSound is where this process's conversation hears and speaks
// when its microphone and speaker are on another device. Nil is this
// computer's own. Set before the first conversation is built.
var conversationSound interface {
	Capture() *audio.Capture
	Player() audio.Engine
	Follow(linksound.Follower) (stop func())
}

// conversationMeetings says whether a meeting asked for in this process's
// conversation can be recorded now. Nil is nowhere to record one: nothing
// here shows a recorder. Set before the first conversation is built.
var conversationMeetings func() bool

// recordsHere is conversationMeetings for a terminal with the recorder in it.
func recordsHere() bool { return true }

// takeConnectedSound has the conversations of this process use the microphone
// and speaker of whichever device takes the seat, which is to be listened
// with.
func takeConnectedSound() *linksound.Seat {
	seat := linksound.NewSeat()
	conversationSound = seat
	appTUI.PreviewThrough(seat.Player())
	return seat
}

// connectSound points a conversation being built at the connected device.
func connectSound(opts *voiceagent.Options, cfg *config.Config) {
	if conversationSound == nil {
		return
	}
	if !opts.Silent {
		opts.Player = conversationSound.Player()
		playback.ApplyEngineVolume(opts.Player, config.PlaybackVolumeOf(cfg))
	}
	if !opts.TextOnly {
		opts.Capture = conversationSound.Capture()
	}
}

// withConnectedSound has each conversation follow the device: with none
// connected its replies are text.
func withConnectedSound(build appTUI.RuntimeBuilder) appTUI.RuntimeBuilder {
	return func(ctx context.Context, progress appTUI.BuildProgress, sessionID, personaID string) (*appTUI.ConversationRuntime, error) {
		rt, err := build(ctx, progress, sessionID, personaID)
		if err != nil || conversationSound == nil {
			return rt, err
		}
		say := func(text string) { rt.Bus.Emit(events.Info{Message: text}) }
		interrupts := rt.SessionCfg.BargeInEnabled
		var once sync.Once
		stop := conversationSound.Follow(linksound.Follower{
			Notice: say,
			Changed: func(now linksound.State) {
				rt.Pipeline.SetOutputAway(!now.Held)
				if now.Held && !now.EchoRemoved && interrupts {
					once.Do(func() {
						say("Talking over a reply does not interrupt it here: the computer you are at does not remove echo. Turn on the voice front end in Obey Voice's settings there, and connect again. The stop key still works.")
					})
				}
			},
		})
		cleanup := rt.Cleanup
		rt.Cleanup = func() {
			stop()
			cleanup()
		}
		return rt, nil
	}
}
