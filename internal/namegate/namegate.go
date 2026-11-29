// Package namegate is name summon for a conversation session, shared by every
// way a session is run: the terminal app and the loop with no interface. It
// builds the gate the running product asks for and keeps it in step with the
// conversation, so the two cannot come to disagree about when the assistant
// is listening.
package namegate

import (
	"slices"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/summon"
)

// New builds the gate for a session whose agent is agentName. others are
// further names that address the session: the rest of the cast, where saying
// a persona's name selects it.
//
// A product may make the name a wake word (config.Product.StayAwake). The
// same window then follows the name and follows each reply, so the assistant
// stays in the conversation for as long as it is going. Follow keeps the gate
// in step with the turns; without it only the name opens the window.
//
// It returns summon.ErrNoName when there is nothing to answer to: a gate with
// no names would silently swallow every utterance.
func New(agentName string, cfg *config.Config, others ...string) (*summon.Gate, error) {
	awake := config.CurrentProduct().StayAwake
	return summon.NewGate(agentName, append(slices.Clone(cfg.NameSummonAliases), others...),
		summon.WithWake(awake), summon.WithFollowUp(awake))
}

// Follow holds the gate open while a turn is in progress and starts the quiet
// countdown when the reply ends. Without the first half, speaking over a long
// reply ("stop") would need the name, because the window the name opened had
// run out while the assistant was still talking. It does nothing useful for a
// gate with no stay-awake window. The returned function stops following.
func Follow(bus *events.Bus, gate *summon.Gate) (stop func()) {
	return bus.SubscribeAll(func(e events.Event) {
		switch e.(type) {
		case events.ThinkingStarted, events.SpeakingStarted:
			gate.Woke()
		case events.SpeakingComplete, events.ResponseReady:
			gate.ReplyEnded()
		}
	})
}

// ListCast reads the personas on disk; tests replace it.
var ListCast = persona.List

// CastNames are the names and aliases of every persona that can be selected.
// A persona that cannot be read is left out: it cannot answer either.
func CastNames() []string {
	profiles, err := ListCast()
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

// Applies reports whether a session gets a gate at all, and if so which other
// names it must know. hasSelector says the session routes what it hears
// through persona selection.
//
// Obey Voice keeps the selector's own routing (a spoken name switches persona,
// nameless speech goes to the persona already talking) and installs no gate in
// front of it. A product built on Obey Voice, an assistant that answers only
// to its name, gets the gate, which then has to know the whole cast.
func Applies(cfg *config.Config, hasSelector bool) (ok bool, cast []string) {
	if cfg == nil || !cfg.NameSummonEnabled || config.NameSummonSelfTriggerRisk(cfg) {
		return false, nil
	}
	if !hasSelector {
		return true, nil
	}
	if config.IsObeyVoice() {
		return false, nil
	}
	return true, CastNames()
}
