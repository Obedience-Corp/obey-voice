package tui

import (
	"cmp"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/Obedience-Corp/obey-voice/internal/persona"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/summon"
)

// nameSummonOffMessage is what a session says when the config asks for name
// summon but the machine cannot host it safely (D5 fails closed).
const nameSummonOffMessage = "Name summon is on but the voice front end is off — leaving it off this session so playback cannot summon the agent. See obey-voice doctor."

// summonGate is this session's name summon: the library gate that matches the
// wake words, and the flag that stands it down while the talk key owns the
// turn.
type summonGate struct {
	gate *summon.Gate
	// keyTurn is shared with the pipeline goroutine that evaluates the gate,
	// which is why it is atomic and not a plain bool on the model.
	keyTurn *atomic.Bool
	// namesAnotherPersona is the session's own test for an utterance that
	// picks a persona by one of its exact forms ("@jarvis", "switch to
	// Jarvis"). Nil in a session with no persona selection.
	namesAnotherPersona func(string) bool
}

// veto is the pipeline's AddressGate. An empty string lets the turn run.
func (g *summonGate) veto(text string) string {
	if g.keyTurn.Load() {
		return ""
	}
	// Picking a persona is addressing one, whatever words it takes.
	if g.namesAnotherPersona != nil && g.namesAnotherPersona(text) {
		return ""
	}
	return g.gate.Veto(text)
}

// names renders the wake words for the activity panel.
func (g *summonGate) names() string {
	return strings.Join(g.gate.Names(), ", ")
}

// addressGate builds this session's name summon and returns the pipeline hook.
// Nil when the persona has no name to answer to: a matcher with no wake words
// matches nothing, and installing it would silently swallow every utterance.
//
// others are further names that address the session: the rest of the cast in
// a session where saying a persona's name selects it.
func (m *conversationModel) addressGate(cfg *config.Config, others ...string) func(string) string {
	// A product may make the name a wake word: see config.Product.StayAwake.
	// The same window follows the name and follows each reply, so the
	// assistant stays in the conversation for as long as it is going.
	awake := config.CurrentProduct().StayAwake
	gate, err := summon.NewGate(m.agentName, append(slices.Clone(cfg.NameSummonAliases), others...),
		summon.WithWake(awake), summon.WithFollowUp(awake))
	if err != nil {
		return nil
	}
	if m.talkKeyTurn == nil {
		m.talkKeyTurn = new(atomic.Bool)
	}
	m.nameSummon = &summonGate{gate: gate, keyTurn: m.talkKeyTurn}
	return m.nameSummon.veto
}

// keepAwake holds the gate open while a turn is in progress and starts the
// quiet countdown when the reply ends. Without the first half, speaking over a
// long reply ("stop") would need the name, because the window that the name
// opened had run out while the assistant was still talking.
func keepAwake(bus *events.Bus, gate *summon.Gate) (stop func()) {
	return bus.SubscribeAll(func(e events.Event) {
		switch e.(type) {
		case events.ThinkingStarted, events.SpeakingStarted:
			gate.Woke()
		case events.SpeakingComplete, events.ResponseReady:
			gate.ReplyEnded()
		}
	})
}

// listCast reads the personas on disk; tests replace it.
var listCast = persona.List

// castNames are the names and aliases of every persona that can be selected.
// A persona that cannot be read is left out: it cannot answer either.
func (m *conversationModel) castNames() []string {
	profiles, err := listCast()
	if err != nil {
		return nil
	}
	var names []string
	for _, p := range profiles {
		if p == nil || p.Inactive {
			continue
		}
		names = append(names, p.DisplayName)
		names = append(names, p.Aliases...)
	}
	return names
}

// keyOwnsTurn records whether the talk key opened the turn now in flight.
// Pressing the key is itself an address, so name summon stands down for it.
func (m *conversationModel) keyOwnsTurn(owns bool) {
	if m.talkKeyTurn != nil {
		m.talkKeyTurn.Store(owns)
	}
}

// installNameSummon wires the name gate onto the session's pipeline, or says
// why it is not wired. Called after startConversation: the event bus and the
// activity panel it writes to are set up there, and the first turn is still
// only a queued Cmd at that point.
func (a *App) installNameSummon(rt *ConversationRuntime) {
	cfg := cmp.Or(rt.SessionCfg, a.cfg)
	if cfg == nil || !cfg.NameSummonEnabled || rt.Pipeline == nil {
		return
	}
	// Without a front-end the microphone hears the speakers, so the agent
	// would answer its own voice saying its own name (D5, R2).
	if config.NameSummonSelfTriggerRisk(cfg) {
		a.conversation.emit(events.Info{Message: nameSummonOffMessage})
		return
	}
	// A session with persona selection routes what it hears through the
	// selector, which switches persona on a spoken name and sends nameless
	// speech to the persona already talking. Obey Voice keeps that routing
	// and installs no gate in front of it. A product built on Obey Voice
	// (an assistant that answers only to its name) gets the gate, which then
	// has to know the whole cast: "Jarvis, ..." is addressed even while
	// Samantha is the one talking, and the selector then switches.
	var cast []string
	if rt.Pipeline.AdmitInput != nil {
		if config.IsObeyVoice() {
			return
		}
		cast = a.conversation.castNames()
	}
	gate := a.conversation.addressGate(cfg, cast...)
	if gate == nil {
		return
	}
	a.conversation.nameSummon.namesAnotherPersona = rt.Pipeline.NamesOtherPersona
	rt.Pipeline.AddressGate = gate
	if config.CurrentProduct().StayAwake > 0 && rt.Bus != nil {
		stop := keepAwake(rt.Bus, a.conversation.nameSummon.gate)
		cleanup := rt.Cleanup
		rt.Cleanup = func() {
			stop()
			if cleanup != nil {
				cleanup()
			}
		}
	}
	a.conversation.appendActivity("name summon", a.conversation.nameSummon.names(), 0)
}
