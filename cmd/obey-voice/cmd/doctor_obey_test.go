package cmd

import (
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// A persona may select Obey while the installation's own brain is another
// provider. The tool policy then decides whether that persona's turns run, and
// doctor has to say so before a turn fails.
func TestDoctorSaysWhenAPersonasObeyPolicyRefusesItsTurns(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	writeWorkPersona(t, "nova", persona.Brain{Provider: "obey", Model: "qwen4", Work: config.WorkOwn})
	cfg := healthyBrain(&config.Config{VoiceWorkerProvider: "ollama", VoiceWorkerModel: "qwen3:8b"})

	// The default policy delegates to the daemon, so nothing is wrong.
	out, err := runDoctorCmd(t, cfg, t.TempDir(), okLookPath, nil, false)
	if err != nil {
		t.Fatalf("doctor: %v\n%s", err, out)
	}
	if got := doctorLine(t, out, "obey-tool-policy persona nova"); !strings.Contains(got, "[OK  ]") {
		t.Errorf("default policy: %q", got)
	}

	// Strict refuses a tools-off turn. With tiered workers the persona is
	// routed through the private route classifier, which runs one of those, so
	// every conversational turn fails.
	cfg.ObeyToolPolicy = "strict"
	host := "http://127.0.0.1:11434"
	tiered := config.DefaultVoiceWorkers()
	tiered.Mode, tiered.Policy.ChargePolicy = config.WorkerModeTiered, "advisory"
	tiered.Tiers.Simple.Enabled = true
	tiered.Tiers.Simple.Assignment = &config.WorkerAssignment{Provider: "ollama", Model: "first:7b", EndpointRef: &host, Billing: config.WorkerBillingLocal}
	cfg.VoiceWorkers = tiered
	out, err = runDoctorCmd(t, cfg, t.TempDir(), okLookPath, nil, false)
	if err == nil {
		t.Fatalf("doctor accepted a persona whose turns all fail:\n%s", out)
	}
	got := doctorLine(t, out, "obey-tool-policy persona nova")
	if !strings.Contains(got, "[FAIL]") || !strings.Contains(got, "route classifier") {
		t.Errorf("strict policy: %q", got)
	}
	if !strings.Contains(out, "obey-voice config set obey_tool_policy daemon") {
		t.Errorf("strict policy has no remedy:\n%s", out)
	}
}
