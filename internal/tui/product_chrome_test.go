package tui

import (
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// A product that offers neither /workers nor /menu is not told to type them.
func TestFooterNamesOnlyCommandsTheProductOffers(t *testing.T) {
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora", ChatOnly: true, ChatCommands: []string{"/clear"}})
	for _, width := range []int{60, 80, 120} {
		m := sizedConversation(t, width, 24)
		lines := strings.Split(stripANSI(m.View()), "\n")
		footer := lines[len(lines)-1]
		if strings.Contains(footer, "/workers") || strings.Contains(footer, "/menu") || strings.Contains(footer, "Workers") {
			t.Fatalf("idle footer at %d: %s", width, footer)
		}
		// Work that is running is still reported, without a command to open it.
		m.handleEvent(events.JobStarted{ID: "x", Task: "long task"})
		lines = strings.Split(stripANSI(m.View()), "\n")
		footer = lines[len(lines)-1]
		if strings.Contains(footer, "/workers") || strings.Contains(footer, "/menu") || !strings.Contains(footer, "1 run") {
			t.Fatalf("busy footer at %d: %s", width, footer)
		}
	}
}

// A product that keeps /workers but opens straight into the chat has no menu
// to go back to.
func TestFooterKeepsWorkersWithoutAMenu(t *testing.T) {
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora", ChatOnly: true})
	label := workerFooterLabel(workersCountLabel(0, 0, true), 80)
	if label != "Workers: idle · /workers" {
		t.Fatalf("label = %q", label)
	}
}

func TestHeaderNamesTheOpenAISpeechModel(t *testing.T) {
	cfg := &config.Config{TTSProvider: config.OpenAISpeechProviderName}
	got := ttsBadgeLabel(cfg)
	if strings.Contains(got, "unconfigured") || !strings.Contains(got, config.OpenAISpeechModel(cfg)) {
		t.Fatalf("ttsBadgeLabel() = %q, want the model %q", got, config.OpenAISpeechModel(cfg))
	}
}
