package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

func TestCtrlKShowsFinalizedThinkingInThread(t *testing.T) {
	m := sizedConversation(t, 100, 24)
	m.ready = true

	m.handleEvent(events.ThinkingStarted{})
	m.handleEvent(events.ThinkingDelta{Text: "Rayleigh scattering in air."})
	m.handleEvent(events.ResponseDelta{Text: "Because air scatters blue light."})
	m.handleEvent(events.ResponseReady{Response: "Because air scatters blue light."})

	hidden := stripANSI(m.View())
	if strings.Contains(hidden, "Rayleigh scattering") {
		t.Fatalf("thinking leaked into transcript while hidden:\n%s", hidden)
	}
	if !strings.Contains(hidden, "Because air scatters blue light.") {
		t.Fatalf("spoken reply missing while thinking hidden:\n%s", hidden)
	}

	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	if !m.showThink {
		t.Fatal("ctrl+k did not enable thinking blocks")
	}
	shown := stripANSI(m.View())
	if !strings.Contains(shown, "thinking") {
		t.Fatalf("thinking label missing after ctrl+k:\n%s", shown)
	}
	if !strings.Contains(shown, "Rayleigh scattering in air.") {
		t.Fatalf("think body missing after ctrl+k:\n%s", shown)
	}
	if !strings.Contains(shown, "Because air scatters blue light.") {
		t.Fatalf("spoken reply missing after ctrl+k:\n%s", shown)
	}
	if !strings.Contains(shown, "think") {
		t.Fatalf("footer chip missing after ctrl+k:\n%s", shown)
	}

	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	if m.showThink {
		t.Fatal("ctrl+k did not hide thinking blocks")
	}
	hiddenAgain := stripANSI(m.View())
	if strings.Contains(hiddenAgain, "Rayleigh scattering") {
		t.Fatalf("thinking still in thread after hide:\n%s", hiddenAgain)
	}
}

func TestThinkCommandOnOff(t *testing.T) {
	runner := &fakeTurnRunner{}
	m, _ := startedConversation(t, runner, false)

	m.handleEvent(events.ThinkingStarted{})
	m.handleEvent(events.ThinkingDelta{Text: "plan the greeting"})
	m.handleEvent(events.ResponseReady{Response: "Hello there."})

	m, _ = typeAndEnter(m, "/think on")
	if !m.showThink {
		t.Fatal("/think on did not enable thinking blocks")
	}
	if !strings.Contains(stripANSI(m.View()), "plan the greeting") {
		t.Fatalf("/think on did not reveal think body:\n%s", stripANSI(m.View()))
	}
	if len(runner.texts()) != 0 {
		t.Fatalf("/think reached the brain: %v", runner.texts())
	}

	m, _ = typeAndEnter(m, "/think off")
	if m.showThink {
		t.Fatal("/think off did not hide thinking blocks")
	}
	if strings.Contains(stripANSI(m.View()), "plan the greeting") {
		t.Fatalf("/think off left think body in the thread:\n%s", stripANSI(m.View()))
	}
}

func TestCopyIgnoresThinkingBlocks(t *testing.T) {
	m := sizedConversation(t, 80, 24)
	clip := &testClipboard{}
	m.deps.clipboard = clip

	m.handleEvent(events.ThinkingStarted{})
	m.handleEvent(events.ThinkingDelta{Text: "private scratchpad"})
	m.handleEvent(events.ResponseReady{Response: "Public answer."})
	m.toggleShowThink()

	if strings.Contains(m.lastAssistantText, "private scratchpad") {
		t.Fatalf("lastAssistantText included thinking: %q", m.lastAssistantText)
	}
	m.copyLastAssistant()
	if clip.value != "Public answer." {
		t.Fatalf("copy included thinking: %q", clip.value)
	}
	if !strings.Contains(stripANSI(m.View()), "private scratchpad") {
		t.Fatalf("toggle should show thinking in the thread:\n%s", stripANSI(m.View()))
	}
}

func TestThinkingOnlyTurnAppearsWhenToggled(t *testing.T) {
	m := sizedConversation(t, 80, 24)
	m.ready = true

	m.handleEvent(events.ThinkingStarted{})
	m.handleEvent(events.ThinkingDelta{Text: "plan the greeting"})
	m.handleEvent(events.ResponseReady{Response: ""})

	hidden := stripANSI(m.View())
	if strings.Contains(hidden, "no reply") {
		t.Fatalf("thinking-only empty painted no-reply placeholder:\n%s", hidden)
	}
	if strings.Contains(hidden, "plan the greeting") {
		t.Fatalf("thinking-only turn visible while hidden:\n%s", hidden)
	}

	m.toggleShowThink()
	shown := stripANSI(m.View())
	if !strings.Contains(shown, "plan the greeting") {
		t.Fatalf("thinking-only turn missing after toggle:\n%s", shown)
	}
	if strings.Contains(shown, "no reply") {
		t.Fatalf("toggle revealed no-reply placeholder:\n%s", shown)
	}
}

func TestSeededThinkTagsHonorToggle(t *testing.T) {
	m := sizedConversation(t, 80, 24)
	m.seedTranscript([]brain.Turn{{
		Role:    "assistant",
		Content: "<think>hidden plan</think>\nHello there.",
	}})

	hidden := stripANSI(m.View())
	if strings.Contains(hidden, "hidden plan") {
		t.Fatalf("seeded think visible while hidden:\n%s", hidden)
	}
	if !strings.Contains(hidden, "Hello there.") {
		t.Fatalf("seeded spoken reply missing:\n%s", hidden)
	}

	m.toggleShowThink()
	shown := stripANSI(m.View())
	if !strings.Contains(shown, "hidden plan") {
		t.Fatalf("seeded think missing after toggle:\n%s", shown)
	}
	if strings.Contains(shown, "<think>") {
		t.Fatalf("raw think tags leaked after toggle:\n%s", shown)
	}
}

func TestLiveThinkingHiddenWhenToggleOff(t *testing.T) {
	m := sizedConversation(t, 80, 24)
	m.ready = true

	m.handleEvent(events.ThinkingStarted{})
	m.handleEvent(events.ThinkingDelta{Text: "live scratchpad"})

	view := stripANSI(m.View())
	if strings.Contains(view, "live scratchpad") {
		t.Fatalf("live thinking text shown while toggle off:\n%s", view)
	}
	if strings.Contains(view, "● "+m.agentName) {
		t.Fatalf("empty reply bubble drawn for hidden thinking:\n%s", view)
	}
	if !strings.Contains(view, m.agentName+" thinking") {
		t.Fatalf("thinking state missing while its text is hidden:\n%s", view)
	}

	m.handleEvent(events.ResponseDelta{Text: "Hello there."})
	view = stripANSI(m.View())
	if strings.Contains(view, "live scratchpad") {
		t.Fatalf("live thinking text shown beside the streaming reply:\n%s", view)
	}
	if !strings.Contains(view, "Hello there.") {
		t.Fatalf("streaming reply missing:\n%s", view)
	}
}

func TestLiveThinkingHiddenInShortTerminalStillSaysThinking(t *testing.T) {
	m := sizedConversation(t, 80, 12)
	m.ready = true

	m.handleEvent(events.ThinkingStarted{})
	m.handleEvent(events.ThinkingDelta{Text: "live scratchpad"})

	view := stripANSI(m.View())
	if strings.Contains(view, "live scratchpad") {
		t.Fatalf("live thinking text shown while toggle off:\n%s", view)
	}
	if !strings.Contains(view, "thinking") {
		t.Fatalf("no thinking state without the stage panel:\n%s", view)
	}
}

func TestLiveThinkingStreamsWhenToggleOn(t *testing.T) {
	m := sizedConversation(t, 80, 24)
	m.ready = true
	m.showThink = true

	m.handleEvent(events.ThinkingStarted{})
	m.handleEvent(events.ThinkingDelta{Text: "live scratchpad"})
	m.handleEvent(events.ThinkingDelta{Text: " grows"})

	view := stripANSI(m.View())
	if !strings.Contains(view, "live scratchpad grows") {
		t.Fatalf("live thinking missing while toggle on:\n%s", view)
	}
}

func TestToggleMidStreamShowsAndHidesLiveThinking(t *testing.T) {
	m := sizedConversation(t, 80, 24)
	m.ready = true

	m.handleEvent(events.ThinkingStarted{})
	m.handleEvent(events.ThinkingDelta{Text: "live scratchpad"})

	m.toggleShowThink()
	shown := stripANSI(m.View())
	if !strings.Contains(shown, "live scratchpad") {
		t.Fatalf("toggle on did not reveal thinking already streamed:\n%s", shown)
	}
	if strings.Contains(shown, "No thinking to show") {
		t.Fatalf("toggle on reported no thinking during a thinking turn:\n%s", shown)
	}

	m.toggleShowThink()
	m.handleEvent(events.ThinkingDelta{Text: " more"})
	hidden := stripANSI(m.View())
	if strings.Contains(hidden, "live scratchpad") {
		t.Fatalf("toggle off left live thinking on screen:\n%s", hidden)
	}

	m.handleEvent(events.ResponseReady{Response: "Hello there."})
	m.toggleShowThink()
	final := stripANSI(m.View())
	if !strings.Contains(final, "live scratchpad more") {
		t.Fatalf("thinking streamed while hidden was not kept for the finished turn:\n%s", final)
	}
}

func TestCtrlKRecoversThinkTagsLeakedOntoResponseDelta(t *testing.T) {
	m := sizedConversation(t, 100, 24)
	m.ready = true

	m.handleEvent(events.ThinkingStarted{})
	m.handleEvent(events.ResponseDelta{Text: "<think>Rayleigh scattering in air.</think>\nBecause air scatters blue light."})
	m.handleEvent(events.ResponseReady{Response: "Because air scatters blue light."})

	hidden := stripANSI(m.View())
	if strings.Contains(hidden, "Rayleigh scattering") {
		t.Fatalf("leaked think visible while hidden:\n%s", hidden)
	}
	if strings.Contains(hidden, "<think>") {
		t.Fatalf("raw think tags in the spoken bubble:\n%s", hidden)
	}
	if !strings.Contains(hidden, "Because air scatters blue light.") {
		t.Fatalf("spoken reply missing:\n%s", hidden)
	}

	m.toggleShowThink()
	shown := stripANSI(m.View())
	if !strings.Contains(shown, "thinking") {
		t.Fatalf("thinking label missing after ctrl+k:\n%s", shown)
	}
	if !strings.Contains(shown, "Rayleigh scattering in air.") {
		t.Fatalf("think body missing after ctrl+k:\n%s", shown)
	}
	if strings.Contains(shown, "<think>") {
		t.Fatalf("raw think tags after toggle:\n%s", shown)
	}
}

func TestCtrlKRecoversThinkTagsOnResponseReadyOnly(t *testing.T) {
	m := sizedConversation(t, 80, 24)
	m.ready = true

	m.handleEvent(events.ResponseReady{Response: "<think>hidden plan</think>\nHello there."})
	m.toggleShowThink()
	shown := stripANSI(m.View())
	if !strings.Contains(shown, "hidden plan") {
		t.Fatalf("think missing from ResponseReady tags:\n%s", shown)
	}
	if strings.Contains(shown, "<think>") {
		t.Fatalf("raw tags leaked:\n%s", shown)
	}
	if !strings.Contains(shown, "Hello there.") {
		t.Fatalf("spoken reply missing:\n%s", shown)
	}
}

func TestThinkToggleLeavesActivity(t *testing.T) {
	m := sizedConversation(t, 100, 24)
	m.activityFocused = true
	m.toggleShowThink()
	if m.activityFocused {
		t.Fatal("enabling thinking should return to chat")
	}
}
