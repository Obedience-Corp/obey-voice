package tui

import (
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func TestTimersRowTogglesVoiceTimers(t *testing.T) {
	saved := map[string]any{}
	m := talkSettings(t, &config.Config{VoiceTimers: true}, saved)
	if row := toolRowNamed(t, &m, "Timers and reminders"); row.key != "voice_timers" || row.value != onOff(true) {
		t.Fatalf("timers row = %+v", row)
	}
	m = enter(m)
	if saved["voice_timers"] != false || m.cfg.VoiceTimers || !strings.Contains(m.message, "Timers and reminders OFF") {
		t.Fatalf("saved %v cfg %v message %q", saved["voice_timers"], m.cfg.VoiceTimers, m.message)
	}
	if row := toolRowNamed(t, &m, "Timers and reminders"); row.value != onOff(false) {
		t.Fatalf("row after toggle = %q", row.value)
	}
}

func TestTodoRowTogglesVoiceTodos(t *testing.T) {
	saved := map[string]any{}
	m := talkSettings(t, &config.Config{VoiceTodos: true}, saved)
	if row := toolRowNamed(t, &m, "Persona todo list"); row.key != "voice_todos" || row.value != onOff(true) {
		t.Fatalf("todo row = %+v", row)
	}
	m = enter(m)
	if saved["voice_todos"] != false || m.cfg.VoiceTodos || !strings.Contains(m.message, "Persona todo list OFF") {
		t.Fatalf("saved %v cfg %v message %q", saved["voice_todos"], m.cfg.VoiceTodos, m.message)
	}
	if row := toolRowNamed(t, &m, "Persona todo list"); row.value != onOff(false) {
		t.Fatalf("row after toggle = %q", row.value)
	}
}

func TestTimerSoundRowTogglesVoiceTimerSound(t *testing.T) {
	saved := map[string]any{}
	m := talkSettings(t, &config.Config{VoiceTimerSound: true}, saved)
	if row := toolRowNamed(t, &m, "Timer sound"); row.key != "voice_timer_sound" || row.value != onOff(true) {
		t.Fatalf("timer sound row = %+v", row)
	}
	m = enter(m)
	if saved["voice_timer_sound"] != false || m.cfg.VoiceTimerSound || !strings.Contains(m.message, "Timer sound OFF") {
		t.Fatalf("saved %v cfg %v message %q", saved["voice_timer_sound"], m.cfg.VoiceTimerSound, m.message)
	}
}

func TestMeetingsRowTogglesVoiceMeetings(t *testing.T) {
	saved := map[string]any{}
	m := talkSettings(t, &config.Config{VoiceMeetings: true}, saved)
	if row := toolRowNamed(t, &m, "Record meetings when asked"); row.key != "voice_meetings" || row.value != onOff(true) {
		t.Fatalf("meetings row = %+v", row)
	}
	m = enter(m)
	if saved["voice_meetings"] != false || m.cfg.VoiceMeetings || !strings.Contains(m.message, "Recording meetings when asked OFF") {
		t.Fatalf("saved %v cfg %v message %q", saved["voice_meetings"], m.cfg.VoiceMeetings, m.message)
	}
}
