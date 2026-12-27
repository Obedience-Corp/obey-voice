package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/charmbracelet/x/ansi"
)

func TestTheHeaderCountsWhileTheVoiceLoads(t *testing.T) {
	m := sizedConversation(t, 160, 25)
	m.cfg = &config.Config{TTSProvider: "kokoro"}
	loading := true
	m.deps.voiceLoading = func() (time.Time, bool) { return time.Now().Add(-65 * time.Second), loading }
	if view := ansi.Strip(m.View()); !strings.Contains(view, "loading the voice 1:05") || m.voiceLoadTick() == nil {
		t.Errorf("header while loading:\n%s", view)
	}
	loading = false
	if view := ansi.Strip(m.View()); strings.Contains(view, "loading the voice") || !strings.Contains(view, "tts kokoro") || m.voiceLoadTick() != nil {
		t.Errorf("header when loaded:\n%s", view)
	}
}

func TestADeviceIsToldTheStepsOfAStart(t *testing.T) {
	c := newConversation("Obey")
	c.beginStartup("Obey")
	c.setBuildStage(BuildStage{Label: "Reading settings"})
	c.setBuildStage(BuildStage{Label: "Downloading speech", Download: true, Pct: 40})
	s := desktopModel{app: App{conversation: c}}.state()
	if s.Starting == nil || s.Starting.Since.IsZero() || s.Starting.Step != "Downloading speech" || s.Starting.Percent != 40 || len(s.Starting.Done) != 1 || !s.Busy {
		t.Errorf("starting = %+v", s.Starting)
	}
}
