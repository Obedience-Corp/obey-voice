//go:build !windows

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func TestKeysOnlyATerminalHasAreNamedWhenTheyMatter(t *testing.T) {
	t.Setenv("OPENAI_SPEECH_API_KEY", "terminal-only")
	program := &persona.Profile{Brain: persona.Brain{Provider: "codex"}}
	off := &persona.Profile{Brain: persona.Brain{Provider: "codex"}, Inactive: true}
	speech := config.Config{BrainProvider: "ollama", TTSProvider: "openai-speech", OpenAISpeechURL: "https://speech.example/v1", OpenAISpeechAPIKey: "terminal-only"}
	saved, here := speech, speech
	saved.OpenAISpeechAPIKey, here.OpenAISpeechURL = "saved", "http://localhost:11434/v1"
	for name, one := range map[string]struct {
		cfg      config.Config
		profiles []*persona.Profile
		want     string
	}{
		"local":            {config.Config{BrainProvider: "ollama"}, []*persona.Profile{off}, ""},
		"program":          {config.Config{BrainProvider: "ollama"}, []*persona.Profile{program}, "Sign in to Codex CLI"},
		"decision":         {config.Config{DecisionEnabled: true, DecisionProvider: "openai"}, nil, "key for the decision model in Settings"},
		"decision saved":   {config.Config{DecisionEnabled: true, DecisionProvider: "openai", DecisionAPIKey: "k"}, nil, ""},
		"speech":           {speech, nil, "key for the speech server in Settings"},
		"speech, saved":    {saved, nil, ""},
		"speech, no cloud": {here, nil, ""},
	} {
		got := keysNote(&one.cfg, one.profiles)
		if (one.want == "") != (got == "") || !strings.Contains(got, one.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestTheHostScreenIsToldAndRefused(t *testing.T) {
	dir := t.TempDir()
	a := newApp(t, &host{control: func() (*hostctl.Host, error) { return hostctl.New(dir, "obey-voice", "/nowhere/obey-voice"), nil }})
	a.must("host_watch", map[string]any{"enabled": true})
	status := a.event("host", nil).(map[string]any)
	if status["on"] != false || status["name"] == "" || len(status["devices"].([]any)) != 0 {
		t.Fatalf("the status is %v", status)
	}
	if _, problem := a.answer(a.ask("host_code", nil)); problem != hostctl.ErrOff.Error() {
		t.Fatalf("a code while it is off: %q", problem)
	}
	for _, method := range []string{"host_allow", "host_remove"} {
		if _, problem := a.answer(a.ask(method, map[string]any{"device_id": "unknown", "enabled": true})); problem == "" {
			t.Errorf("%s of an unknown device was answered as done", method)
		}
	}
	a.must("host_watch", nil)

	broken := newApp(t, &host{control: func() (*hostctl.Host, error) { return nil, errors.New("no program") }})
	if _, problem := broken.answer(broken.ask("host_watch", map[string]any{"enabled": true})); problem != "no program" {
		t.Fatalf("broken: %q", problem)
	}
}
