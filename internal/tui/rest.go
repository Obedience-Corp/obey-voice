package tui

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/namegate"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// An assistant running as one agent is there all day, so it must be cheap to
// leave running and deaf to the room: asleep, nothing said nearby is
// recognised, and only a keyword listener hears the microphone
// (internal/namegate.Rest). The chat in a terminal of its own recognises
// everything it hears, as it always has: someone opened it to talk.

// rester is namegate.Rest as the turn driver uses it.
type rester interface {
	Rest(ctx context.Context, idle func()) (listen context.Context, lapsed func() bool, ok bool)
}

// localMicrophone is capture from this machine's microphone, which is what a
// keyword listener can hear.
type localMicrophone interface {
	Start(context.Context) error
	Stop()
	Reset()
}

// listenForNames is voiceagent.ListenForNames; a var so tests need no
// keyword model.
var listenForNames = voiceagent.ListenForNames

// installRest has the agent's voice turns sleep until the name is heard. It
// does nothing, and the chat recognises everything as before, when this is
// not an agent, when the product never sleeps, when the keyword listener is
// turned off (`acoustic_name_enabled: false`) or cannot start, or when the
// audio is not this machine's microphone. Called after name summon is
// installed: the gate it reads is the one the turns go through.
func (a *App) installRest(rt *ConversationRuntime) {
	c := &a.conversation
	cfg := cmp.Or(rt.SessionCfg, a.cfg)
	if a.leave == nil || c.nameSummon == nil || cfg == nil || !cfg.AcousticNameEnabled {
		return
	}
	if config.CurrentProduct().StayAwake <= 0 || !rt.Voice || rt.Pipeline == nil || rt.Bus == nil {
		return
	}
	if _, local := rt.Pipeline.Capture.(localMicrophone); !local {
		return
	}
	bus, gate := rt.Bus, c.nameSummon.gate
	rest := &namegate.Rest{
		Gate:       gate,
		ListenFrom: rt.Pipeline.ListenFrom,
		Asleep:     func(asleep bool) { bus.Emit(events.Resting{Asleep: asleep}) },
	}
	stopListening, err := listenForNames(rt.Pipeline, bus, cfg, gate.Names(), func(err error) {
		bus.Emit(events.Info{Message: fmt.Sprintf("The name listener stopped (%v). Recognising everything heard from here on.", err)})
		rest.Disable()
	})
	if err != nil {
		c.emit(events.Info{Message: fmt.Sprintf("Cannot listen for the name alone (%v). Recognising everything heard.", err)})
		return
	}
	stopFollowing := rest.Follow(bus)
	cleanup := rt.Cleanup
	rt.Cleanup = func() {
		stopFollowing()
		stopListening()
		if cleanup != nil {
			cleanup()
		}
	}
	c.rest = rest
	c.appendActivity("asleep until named", "nothing said nearby is recognised", 0)
}

// spokenResultPoll is how often a turn waiting for a result to be said looks
// again.
const spokenResultPoll = 50 * time.Millisecond

// restedTurn runs one voice turn for an assistant that sleeps: it waits
// asleep until the name is heard, then listens for as long as the name
// gate's windows stay open. yielded is true when the wait or the listening
// ended with nobody speaking to the assistant, or to let finished background
// work be reported: not a failure, and nothing was said.
//
// speaking says a finished job's result is being spoken. A voice turn stops
// whatever is playing as it begins, and asleep there is no turn in flight to
// hold the result back, so the result is let finish: the sleep does not give
// way to report it, and listening does not start, until it has been said.
func restedTurn(ctx context.Context, rest rester, pending, speaking func() bool, run func(context.Context) (string, error)) (text string, err error, yielded bool) {
	restCtx, wake := context.WithCancel(ctx)
	defer wake()
	// Rest calls this on the way in and then once a second while asleep.
	// Work that finishes while asleep has nothing else to interrupt: no
	// recogniser is running to hand the microphone over. Not on the way in,
	// where the driver has just decided this turn goes first.
	entered := false
	idle := func() {
		if entered && pending() && !speaking() {
			wake()
		}
		entered = true
	}
	listen, lapsed, ok := rest.Rest(restCtx, idle)
	if !ok {
		return "", ctx.Err(), ctx.Err() == nil
	}
	for speaking() {
		select {
		case <-listen.Done():
		case <-time.After(spokenResultPoll):
			continue
		}
		break
	}
	text, err = run(listen)
	if nobody := lapsed(); nobody && ctx.Err() == nil {
		return "", nil, true
	}
	return text, err, false
}
