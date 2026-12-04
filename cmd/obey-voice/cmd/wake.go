//go:build !integration

package cmd

import (
	"context"
	"fmt"
	"io"

	"github.com/Obedience-Corp/obey-voice/internal/app"
	"github.com/Obedience-Corp/obey-voice/internal/namegate"
	"github.com/Obedience-Corp/obey-voice/internal/presence"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/summon"
)

// microphone is capture from this machine's microphone. Injected and remote
// audio sources are not it, and a keyword listener cannot hear them.
type microphone interface {
	Start(context.Context) error
	Stop()
	Reset()
}

// restUntilNamed makes a product's assistant, left running with no
// interface, cheap to leave running and deaf to the room: while it is asleep
// nothing is recognised, and only a keyword listener hears the microphone
// (internal/namegate.Rest). It returns nil when this run is not that, or when
// the keyword listener cannot be started, and the loop then recognises
// everything it hears as before. `acoustic_name_enabled: false` is the
// switch: without the keyword model there is nothing to wake it.
func restUntilNamed(rt *appTUI.ConversationRuntime, nameGate *summon.Gate, out io.Writer) (rest app.Rester, stop func()) {
	stop = func() {}
	if config.IsObeyVoice() || textMode || noVoice || nameGate == nil || rt == nil || rt.Pipeline == nil || rt.Bus == nil {
		return nil, stop
	}
	cfg := rt.SessionCfg
	if config.CurrentProduct().StayAwake <= 0 || cfg == nil || !cfg.AcousticNameEnabled {
		return nil, stop
	}
	if _, local := rt.Pipeline.Capture.(microphone); !local {
		return nil, stop
	}
	r := &namegate.Rest{
		Gate:       nameGate,
		ListenFrom: rt.Pipeline.ListenFrom,
		Note:       func(text string) { fmt.Fprintf(out, "  %s\n", text) },
		Asleep: func(asleep bool) {
			if asleep {
				backgroundPresence.Set(presence.Asleep)
			} else {
				backgroundPresence.Set(presence.Listening)
			}
		},
	}
	stopListening, err := voiceagent.ListenForNames(rt.Pipeline, rt.Bus, cfg, nameGate.Names(), func(err error) {
		fmt.Fprintf(out, "  The name listener stopped (%v). Recognising everything heard from here on.\n", err)
		r.Disable()
	})
	if err != nil {
		fmt.Fprintf(out, "  Cannot listen for the name alone (%v). Recognising everything heard.\n", err)
		return nil, stop
	}
	stopFollowing := r.Follow(rt.Bus)
	fmt.Fprintln(out, "  Asleep, nothing said nearby is recognised: only the name is listened for.")
	return r, func() {
		stopFollowing()
		stopListening()
	}
}
