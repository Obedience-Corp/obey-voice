package brain

import (
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func TestObeyToolPolicyMode(t *testing.T) {
	for _, test := range []struct {
		policy string
		tools  bool
		mode   string
	}{
		{"strict", true, "supervised"},
		{"daemon", true, "supervised"},
		{"daemon", false, "discussion"},
		{"autonomous", true, "autonomous"},
		{"autonomous", false, "discussion"},
		{"strict", false, ""},
	} {
		cfg := &config.Config{ObeyProvider: "p", ObeyModel: "m", ObeyToolPolicy: test.policy}
		if err := validateObeyConfig(cfg); err != nil {
			t.Fatalf("%s: %v", test.policy, err)
		}
		options, err := (&ObeyBrain{cfg: cfg}).runOptions(test.tools)
		if test.mode == "" {
			if err == nil {
				t.Fatalf("%s tools=%v: want refusal", test.policy, test.tools)
			}
			continue
		}
		if err != nil || options.Mode != test.mode {
			t.Fatalf("%s tools=%v: got %v, %v; want %s", test.policy, test.tools, options, err, test.mode)
		}
	}
}

func TestObeyAgentProfileReachesTheSession(t *testing.T) {
	b := obeyTestBrain(nil)
	b.cfg.ObeyAgentProfile = " voice-assistant "
	opts, err := b.runOptions(true)
	if err != nil {
		t.Fatal(err)
	}
	if opts.AgentProfile != "voice-assistant" {
		t.Fatalf("agent profile = %q", opts.AgentProfile)
	}
}
