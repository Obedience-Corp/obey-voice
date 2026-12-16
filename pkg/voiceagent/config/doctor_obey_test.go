package config

import (
	"strings"
	"testing"
)

// tieredWorkersConfig is the worker setup that routes a persona through the
// private route classifier: tiered mode with a tier the persona does not do
// inline.
func tieredWorkersConfig() *VoiceWorkers {
	w := &VoiceWorkers{Mode: WorkerModeTiered}
	w.Tiers.Simple.Enabled = true
	return w
}

func TestObeyToolPolicyDefault(t *testing.T) {
	t.Parallel()
	if got := Defaults().ObeyToolPolicy; got != ObeyToolPolicyDaemon {
		t.Fatalf("default obey_tool_policy = %q, want %q", got, ObeyToolPolicyDaemon)
	}
}

func TestObeyToolPolicyOf(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		policy string
		want   string
	}{
		{"", ObeyToolPolicyDaemon},
		{"strict", ObeyToolPolicyStrict},
		{"daemon", ObeyToolPolicyDaemon},
		{"autonomous", ObeyToolPolicyAutonomous},
		{"  daemon  ", ObeyToolPolicyDaemon},
		{"nonsense", "nonsense"},
	} {
		if got := ObeyToolPolicyOf(&Config{ObeyToolPolicy: test.policy}); got != test.want {
			t.Fatalf("policy %q = %q, want %q", test.policy, got, test.want)
		}
	}
}

func TestDiagnoseObeyToolPolicy(t *testing.T) {
	t.Parallel()

	t.Run("another brain says nothing", func(t *testing.T) {
		t.Parallel()
		if diags := DiagnoseObeyToolPolicy(&Config{BrainProvider: "ollama", ObeyToolPolicy: "strict"}); len(diags) != 0 {
			t.Fatalf("diags = %+v, want none", diags)
		}
	})

	t.Run("daemon is fine", func(t *testing.T) {
		t.Parallel()
		diags := DiagnoseObeyToolPolicy(&Config{BrainProvider: "obey", ObeyToolPolicy: "daemon"})
		if len(diags) != 1 || diags[0].Severity != SeverityOK {
			t.Fatalf("diags = %+v, want one ok", diags)
		}
	})

	t.Run("autonomous is fine", func(t *testing.T) {
		t.Parallel()
		diags := DiagnoseObeyToolPolicy(&Config{BrainProvider: "obey", ObeyToolPolicy: "autonomous"})
		if len(diags) != 1 || diags[0].Severity != SeverityOK {
			t.Fatalf("diags = %+v, want one ok", diags)
		}
	})

	t.Run("strict warns when no route needs a tools-off turn", func(t *testing.T) {
		t.Parallel()
		diags := DiagnoseObeyToolPolicy(&Config{BrainProvider: "obey", ObeyToolPolicy: "strict"})
		if len(diags) != 1 || diags[0].Severity != SeverityWarn {
			t.Fatalf("diags = %+v, want one warn", diags)
		}
		if !strings.Contains(diags[0].Remediation, "obey_tool_policy daemon") {
			t.Fatalf("remediation = %q", diags[0].Remediation)
		}
	})

	t.Run("strict fails a persona the tiered workers route through the classifier", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{
			BrainProvider:  "obey",
			ObeyToolPolicy: "strict",
			VoiceWorkers:   tieredWorkersConfig(),
			PersonaWork:    WorkOwn,
		}
		diags := DiagnoseObeyToolPolicy(cfg)
		if len(diags) != 1 || diags[0].Severity != SeverityError {
			t.Fatalf("diags = %+v, want one error", diags)
		}
		if !strings.Contains(diags[0].Detail, "route classifier") {
			t.Fatalf("detail = %q", diags[0].Detail)
		}
	})

	t.Run("strict is fine for a persona that works inline", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{
			BrainProvider:  "obey",
			ObeyToolPolicy: "strict",
			VoiceWorkers:   tieredWorkersConfig(),
			PersonaWork:    WorkInline,
		}
		if !WorksInline(cfg) {
			t.Skip("this installation's policy refuses inline work, so the persona is not inline")
		}
		diags := DiagnoseObeyToolPolicy(cfg)
		if len(diags) != 1 || diags[0].Severity != SeverityWarn {
			t.Fatalf("diags = %+v, want one warn", diags)
		}
	})
	t.Run("a policy Voice does not know is refused", func(t *testing.T) {
		t.Parallel()
		diags := DiagnoseObeyToolPolicy(&Config{BrainProvider: "obey", ObeyToolPolicy: "nonsense"})
		if len(diags) != 1 || diags[0].Severity != SeverityError {
			t.Fatalf("diags = %+v, want one error", diags)
		}
		if !strings.Contains(diags[0].Detail, "nonsense") {
			t.Fatalf("detail = %q", diags[0].Detail)
		}
	})
}

func TestObeyStrictToolsOffRouted(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		cfg  *Config
		want bool
	}{
		{"not obey", &Config{BrainProvider: "ollama", ObeyToolPolicy: "strict", VoiceWorkers: tieredWorkersConfig()}, false},
		{"daemon policy", &Config{BrainProvider: "obey", ObeyToolPolicy: "daemon", VoiceWorkers: tieredWorkersConfig()}, false},
		{"legacy workers", &Config{BrainProvider: "obey", ObeyToolPolicy: "strict"}, false},
		{"tiered and own work", &Config{BrainProvider: "obey", ObeyToolPolicy: "strict", VoiceWorkers: tieredWorkersConfig(), PersonaWork: WorkOwn}, true},
	} {
		if got := ObeyStrictToolsOffRouted(test.cfg); got != test.want {
			t.Fatalf("%s: routed = %v, want %v", test.name, got, test.want)
		}
	}
}
