//go:build !integration

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/Obedience-Corp/obey-voice/internal/app"
	"github.com/Obedience-Corp/obey-voice/internal/standby"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/summon"
)

// A product's assistant can run with no window open, answering to its name.
// When the user opens the chat, that background conversation stands aside:
// it stops listening and releases the microphone until the chat closes. This
// file is both ends of that. Obey Voice itself does neither: its plain loop
// is for scripts, not for leaving running.

// microphone is the part of local capture standing aside needs. Injected and
// remote audio sources do not have it, and are left alone.
type microphone interface {
	Start(context.Context) error
	Stop()
	Reset()
}

// backgroundPause is the app.Pauser of a conversation with no interface.
type backgroundPause struct {
	gate   *standby.Gate
	rt     *appTUI.ConversationRuntime
	mic    microphone
	summon *summon.Gate
	out    io.Writer
	// muted is whether pausing is what silenced the voice, so resuming does
	// not unmute a conversation that was muted before.
	muted bool
}

func (b *backgroundPause) Turn(ctx context.Context) (context.Context, func() bool) {
	return b.gate.Turn(ctx)
}

func (b *backgroundPause) Park(ctx context.Context) bool {
	return b.gate.Park(ctx, b.pause, func() { b.resume(ctx) })
}

func (b *backgroundPause) pause() {
	b.rt.Pipeline.StopPlayback()
	// Silent as well as deaf: a timer that comes due while the chat is open
	// is the chat's to announce, not this conversation's.
	if b.muted = !b.rt.Pipeline.OutputMuted(); b.muted {
		b.rt.Pipeline.SetOutputMuted(true)
	}
	b.mic.Stop()
	backgroundPresence.Pause()
	fmt.Fprintf(b.out, "  Paused: the %s chat is open. The microphone is released.\n", config.CurrentProduct().Name)
}

func (b *backgroundPause) resume(ctx context.Context) {
	if b.muted {
		b.rt.Pipeline.SetOutputMuted(false)
	}
	if err := b.mic.Start(ctx); err != nil {
		fmt.Fprintf(b.out, "  The chat closed, but the microphone would not reopen: %v\n", err)
		return
	}
	// Nothing said while the chat had the microphone was for this
	// conversation, and it starts asleep: the name wakes it again.
	b.mic.Reset()
	b.summon.Sleep()
	backgroundPresence.Resume()
	fmt.Fprintln(b.out, "  The chat closed. Listening again.")
}

// standAsideForChat makes a product's voice conversation with no interface
// pausable by its chat. It returns nil when this run is not that: Obey Voice
// itself, typed input, or audio that is not this machine's microphone. stop
// ends it.
func standAsideForChat(ctx context.Context, rt *appTUI.ConversationRuntime, nameGate *summon.Gate, out io.Writer) (pause app.Pauser, stop func()) {
	stop = func() {}
	if config.IsObeyVoice() || textMode || noVoice || rt == nil || rt.Pipeline == nil {
		return nil, stop
	}
	mic, ok := rt.Pipeline.Capture.(microphone)
	if !ok {
		return nil, stop
	}
	gate := standby.NewGate()
	listener, err := standby.Listen(ctx, config.CurrentProduct().Slug, gate)
	if err != nil {
		if errors.Is(err, standby.ErrUnsupported) {
			return nil, stop
		}
		if errors.Is(err, standby.ErrTaken) {
			fmt.Fprintf(out, "  Another %s is already listening in the background. This one will not step aside for the chat.\n", config.CurrentProduct().Name)
		} else {
			fmt.Fprintf(out, "  Cannot step aside for the chat: %v\n", err)
		}
		return nil, stop
	}
	fmt.Fprintf(out, "  Steps aside while the %s chat is open.\n", config.CurrentProduct().Name)
	return &backgroundPause{gate: gate, rt: rt, mic: mic, summon: nameGate, out: out}, listener.Close
}

// holdBackground pauses the product's background conversation, if one is
// running, for as long as the chat this process is about to open runs. It
// returns once that conversation has released the microphone, and goes on to
// pause one started while the chat is open. release is also what happens if
// this process dies.
func holdBackground() (release func()) {
	if config.IsObeyVoice() {
		return func() {}
	}
	return standby.Keep(context.Background(), config.CurrentProduct().Slug)
}
