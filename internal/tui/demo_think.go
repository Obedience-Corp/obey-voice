package tui

import (
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// demoThinkEnv scripts a thinking turn for VHS recordings. Real mic/TTS/brain
// are not required; the same bus events production turns emit drive the TUI.
const demoThinkEnv = "OBEY_VOICE_DEMO_THINK"

type demoThinkStartedMsg struct{}

func demoThinkEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(demoThinkEnv))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func startDemoThink(bus *events.Bus) tea.Cmd {
	if bus == nil {
		return nil
	}
	return func() tea.Msg {
		go runDemoThink(bus)
		return demoThinkStartedMsg{}
	}
}

func runDemoThink(bus *events.Bus) {
	time.Sleep(500 * time.Millisecond)
	demoThinkTurn(bus, "Why is the sky blue?", []string{
		"The user asked why the sky is blue. ",
		"This is Rayleigh scattering: shorter wavelengths ",
		"scatter more in air than longer ones. ",
		"Blue is shorter than red, so the daytime sky looks blue.",
	}, "The sky looks blue because air scatters short wavelengths more — Rayleigh scattering.")
	// Hold the finished turn so the tape can press Ctrl+K before the next one.
	time.Sleep(9 * time.Second)
	demoThinkTurn(bus, "And why are sunsets red?", []string{
		"A follow-up about sunsets. ",
		"At sunset the light crosses far more air, ",
		"so most of the blue is scattered out of the beam. ",
		"What reaches the eye is the red and orange that is left.",
	}, "At sunset the light travels through more air, which scatters the blue away and leaves the reds.")
	time.Sleep(8 * time.Second)
}

func demoThinkTurn(bus *events.Bus, question string, thinking []string, spoken string) {
	bus.Emit(events.UserInput{Text: question})
	time.Sleep(400 * time.Millisecond)

	bus.Emit(events.ThinkingStarted{})
	time.Sleep(350 * time.Millisecond)
	for _, chunk := range thinking {
		bus.Emit(events.ThinkingDelta{Text: chunk})
		time.Sleep(450 * time.Millisecond)
	}
	time.Sleep(400 * time.Millisecond)

	bus.Emit(events.ResponseStreamingStarted{})
	for _, word := range strings.Fields(spoken) {
		bus.Emit(events.ResponseDelta{Text: word + " "})
		time.Sleep(90 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	bus.Emit(events.ThinkingComplete{Elapsed: 2200 * time.Millisecond})
	bus.Emit(events.ResponseReady{Response: spoken})
}
