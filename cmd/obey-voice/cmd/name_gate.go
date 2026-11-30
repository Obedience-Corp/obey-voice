//go:build !integration

package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/Obedience-Corp/obey-voice/internal/namegate"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/summon"
)

// installNameGate gives the conversation with no interface the same name
// summon the terminal app has, from the same rules (internal/namegate). It is
// what lets a product's assistant run with no window open and still answer
// only to its name: asleep until it hears it, in the conversation while one is
// going, asleep again after quiet.
//
// It says on out what the assistant answers to, or why name summon is off,
// because with no interface there is nowhere else to learn it. The returned
// function stops the gate following the conversation.
func installNameGate(rt *appTUI.ConversationRuntime, out io.Writer) (stop func()) {
	_, stop = installNameGateFor(rt, out)
	return stop
}

// installNameGateFor is installNameGate that also hands back the gate, nil
// when none was installed, for a caller that has to put it back to sleep.
func installNameGateFor(rt *appTUI.ConversationRuntime, out io.Writer) (installed *summon.Gate, stop func()) {
	stop = func() {}
	if rt == nil || rt.Pipeline == nil {
		return nil, stop
	}
	cfg := rt.SessionCfg
	ok, cast := namegate.Applies(cfg, rt.Pipeline.AdmitInput != nil)
	if !ok {
		if cfg != nil && cfg.NameSummonEnabled && config.NameSummonSelfTriggerRisk(cfg) {
			fmt.Fprintln(out, "  Name summon is on but the voice front end is off, so it is left off: playback would summon the agent.")
		}
		return nil, stop
	}
	gate, err := namegate.New(rt.AgentName, cfg, cast...)
	if err != nil {
		return nil, stop
	}
	namesAnotherPersona := rt.Pipeline.NamesOtherPersona
	rt.Pipeline.AddressGate = func(text string) string {
		// Picking a persona is addressing one, whatever words it takes.
		if namesAnotherPersona != nil && namesAnotherPersona(text) {
			return ""
		}
		return gate.Veto(text)
	}
	fmt.Fprintf(out, "  Answers to: %s\n", strings.Join(gate.Names(), ", "))
	if awake := config.CurrentProduct().StayAwake; awake > 0 && rt.Bus != nil {
		fmt.Fprintf(out, "  Say the name to wake it. It keeps listening until %s after the last reply.\n", awake)
		return gate, namegate.Follow(rt.Bus, gate)
	}
	return gate, stop
}
