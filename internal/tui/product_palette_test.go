package tui

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// rosePalette names every role, the way a product with its own look does.
var rosePalette = config.Palette{
	Accent: "#fb7185", User: "#f4ecef", Agent: "#fb7185", Text: "#f4ecef", Dim: "#8f8794",
	Status: "#34d399", Error: "#ff5f57", Select: "#fb7185", Hearing: "#fbbf24",
	Speaking: "#fb7185", Thinking: "#f4ecef", Background: "#17131a", Raised: "#1f1a23",
}

func withPalette(t *testing.T, p config.Palette) {
	t.Helper()
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	applyPalette(p)
	t.Cleanup(func() {
		applyPalette(config.Palette{})
		lipgloss.SetColorProfile(previous)
	})
}

var sgr = regexp.MustCompile("\x1b\\[([0-9;]*)m")

// coloursIn lists every colour a rendered screen sets, as "#rrggbb" for a
// truecolor one and "ansi N" for a numbered terminal slot.
func coloursIn(t *testing.T, screen string) []string {
	t.Helper()
	var found []string
	note := func(c string) {
		if !slices.Contains(found, c) {
			found = append(found, c)
		}
	}
	for _, match := range sgr.FindAllStringSubmatch(screen, -1) {
		codes := strings.Split(match[1], ";")
		for i := 0; i < len(codes); i++ {
			n, _ := strconv.Atoi(codes[i])
			switch {
			case (n == 38 || n == 48) && i+4 < len(codes) && codes[i+1] == "2":
				rgb := make([]int, 3)
				for j := range rgb {
					rgb[j], _ = strconv.Atoi(codes[i+2+j])
				}
				note("#" + hex2(rgb[0]) + hex2(rgb[1]) + hex2(rgb[2]))
				i += 4
			case (n == 38 || n == 48) && i+2 < len(codes) && codes[i+1] == "5":
				note("ansi " + codes[i+2])
				i += 2
			case (n >= 30 && n <= 37) || (n >= 40 && n <= 47) || (n >= 90 && n <= 97) || (n >= 100 && n <= 107):
				note("ansi slot " + codes[i])
			}
		}
	}
	return found
}

// sameColour compares two "#rrggbb" colours, allowing the one step per
// channel the terminal library's colour conversion may round by.
func sameColour(a, b string) bool {
	if len(a) != 7 || len(b) != 7 {
		return a == b
	}
	for i := 1; i < 7; i += 2 {
		x, _ := strconv.ParseInt(a[i:i+2], 16, 0)
		y, _ := strconv.ParseInt(b[i:i+2], 16, 0)
		if x-y > 1 || y-x > 1 {
			return false
		}
	}
	return true
}

func hex2(n int) string {
	s := strconv.FormatInt(int64(n), 16)
	if len(s) == 1 {
		return "0" + s
	}
	return s
}

// conversationScreens renders the conversation in each state that has a
// colour of its own: starting, listening, hearing, thinking, speaking, with
// turns from both sides, a note, an error, and vim's mode badge.
func conversationScreens(t *testing.T) []string {
	t.Helper()
	var screens []string
	m := sizedConversation(t, 120, 40)
	m.cfg = &config.Config{TTSProvider: "openai-speech", STTProvider: "parakeet"}
	shot := func() { screens = append(screens, m.View()) }

	m.startup.begin("")
	shot()
	m.startup = startupState{}
	shot()

	m.handleEvent(events.STTPhase{Phase: "listening"})
	m.handleEvent(events.AudioLevel{Source: "input", Level: 0.8})
	shot()
	m.handleEvent(events.STTPhase{Phase: "hearing"})
	shot()
	m.handleEvent(events.UserInput{Text: "what time is it"})
	m.handleEvent(events.ThinkingStarted{})
	m.handleEvent(events.ThinkingDelta{Text: "They asked for the time."})
	shot()
	m.handleEvent(events.ResponseDelta{Text: "It is nine."})
	m.handleEvent(events.ResponseReady{Response: "It is nine."})
	m.handleEvent(events.SpeakingStarted{})
	m.handleEvent(events.AudioLevel{Source: "output", Level: 0.7})
	shot()
	m.handleEvent(events.SpeakingComplete{})
	m.handleEvent(events.Info{Message: "Not addressed to the assistant: ignored"})
	m.handleEvent(events.Error{Stage: "brain", Message: "the model did not answer"})
	shot()

	for _, r := range "/he" {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	shot()

	m.vim.enabled = true
	for _, mode := range []vimInputMode{vimInsert, vimNormal, vimVisual} {
		m.vim.mode = mode
		shot()
	}
	return screens
}

// A product's palette is the whole look: the conversation paints with its
// colours and nothing else, in every state. A stray Obey Voice cyan, or a
// numbered terminal slot the terminal's own theme would colour, fails here.
func TestProductPaletteIsEveryColourTheConversationUses(t *testing.T) {
	withPalette(t, rosePalette)
	allowed := []string{
		rosePalette.Accent, rosePalette.Text, rosePalette.Dim, rosePalette.Status, rosePalette.Error,
		rosePalette.Hearing, rosePalette.Background, rosePalette.Raised,
	}
	seen := map[string]bool{}
	for i, screen := range conversationScreens(t) {
		for _, colour := range coloursIn(t, screen) {
			seen[colour] = true
			if !slices.ContainsFunc(allowed, func(a string) bool { return sameColour(a, colour) }) {
				t.Errorf("screen %d paints %s, which is not in the product's palette", i, colour)
			}
		}
	}
	// The check means nothing unless the screens really were colourful.
	for _, want := range []string{rosePalette.Accent, rosePalette.Text, rosePalette.Dim, rosePalette.Hearing} {
		if !slices.ContainsFunc(slices.Collect(maps.Keys(seen)), func(c string) bool { return sameColour(want, c) }) {
			t.Errorf("no screen painted %s; the screens rendered do not exercise the palette", want)
		}
	}
}

// One role is enough: the rest keep Obey Voice's colours.
func TestPaletteRolesLeftEmptyKeepObeyVoiceColours(t *testing.T) {
	withPalette(t, config.Palette{Accent: "#fb7185"})
	if colorAccent != lipgloss.Color("#fb7185") || colorUser != lipgloss.Color("#57A6FF") || colorError != lipgloss.Color("#FF5F57") {
		t.Fatalf("accent %s, user %s, error %s", colorAccent, colorUser, colorError)
	}
	if got := titleStyle.GetForeground(); got != lipgloss.Color("#fb7185") {
		t.Fatalf("the title was not rebuilt from the new accent: %v", got)
	}
}

// Obey Voice's own screens are untouched: the same colours as before a
// product could have a palette, and back to them after a product's test.
func TestObeyVoiceKeepsItsColours(t *testing.T) {
	withPalette(t, rosePalette)
	withPalette(t, config.Palette{})
	want := []string{"#8be9fd", "#57a6ff", "#50fa7b", "#6b7280", "#f8f8f2", "#febc2e", "#bd93f9"}
	var seen []string
	for _, screen := range conversationScreens(t) {
		seen = append(seen, coloursIn(t, screen)...)
	}
	for _, colour := range want {
		if !slices.ContainsFunc(seen, func(c string) bool { return sameColour(colour, c) }) {
			t.Errorf("Obey Voice no longer paints %s", colour)
		}
	}
	if slices.ContainsFunc(seen, func(c string) bool { return sameColour("#fb7185", c) }) {
		t.Error("a product's colour stayed after its palette was cleared")
	}
	if productPalette {
		t.Error("the product palette is still marked in force")
	}
}
