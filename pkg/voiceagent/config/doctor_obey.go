package config

import (
	"fmt"
	"strings"
)

// ObeyToolPolicyValues are the tool policies an Obey brain may run under.
const (
	// ObeyToolPolicyStrict refuses a tools-off turn: Obey has no universal
	// tools-off control, so Voice will not claim a turn had no tools when it
	// cannot enforce that.
	ObeyToolPolicyStrict = "strict"
	// ObeyToolPolicyDaemon delegates tool permissions to the daemon.
	ObeyToolPolicyDaemon = "daemon"
	// ObeyToolPolicyAutonomous delegates tool permissions to the daemon and
	// asks for autonomous mode when Voice's tools are on.
	ObeyToolPolicyAutonomous = "autonomous"
)

// ObeyToolPolicyOf is the tool policy cfg runs its Obey brain under. An
// undeclared policy is the default, daemon. A policy Voice does not know is
// returned as it is, so a caller can refuse it instead of running it as
// something else.
func ObeyToolPolicyOf(cfg *Config) string {
	if cfg == nil {
		return ObeyToolPolicyDaemon
	}
	policy := strings.ToLower(strings.TrimSpace(cfg.ObeyToolPolicy))
	switch policy {
	case ObeyToolPolicyStrict, ObeyToolPolicyDaemon, ObeyToolPolicyAutonomous:
		return policy
	case "":
		return ObeyToolPolicyDaemon
	default:
		return policy
	}
}

// ObeyToolPolicyKnown reports whether a policy is one Voice runs.
func ObeyToolPolicyKnown(policy string) bool {
	switch policy {
	case ObeyToolPolicyStrict, ObeyToolPolicyDaemon, ObeyToolPolicyAutonomous:
		return true
	}
	return false
}

// ObeyBrainSelected reports whether cfg's brain is the Obey daemon. It reads
// the effective provider, so a persona that selects Obey counts.
func ObeyBrainSelected(cfg *Config) bool {
	return strings.ToLower(strings.TrimSpace(cfg.BrainProvider)) == "obey"
}

// ObeyStrictToolsOffRouted reports whether an Obey brain under the strict tool
// policy is routed through the private route classifier. The classifier runs a
// turn with no tools, and strict refuses those, so every conversational turn
// fails.
//
// The classifier is what tiered workers use for a brain that routes through
// one. Obey is one of them, so only the worker mode and the persona's own
// work setting decide it.
func ObeyStrictToolsOffRouted(cfg *Config) bool {
	if cfg == nil || !ObeyBrainSelected(cfg) || ObeyToolPolicyOf(cfg) != ObeyToolPolicyStrict {
		return false
	}
	if cfg.VoiceWorkers == nil || cfg.VoiceWorkers.Mode != WorkerModeTiered {
		return false
	}
	return !WorksInline(cfg)
}

// DiagnoseObeyToolPolicy reports how the Obey tool policy shapes the turns
// Voice asks the daemon for. It is read-only and never probes the daemon.
//
// A persona may select Obey while the installation's brain is another
// provider, so the caller passes the effective config for the persona it
// checks.
func DiagnoseObeyToolPolicy(cfg *Config) []Diagnostic {
	if cfg == nil || !ObeyBrainSelected(cfg) {
		return nil
	}
	switch ObeyToolPolicyOf(cfg) {
	case ObeyToolPolicyDaemon:
		return []Diagnostic{{
			Name:     "obey-tool-policy",
			Severity: SeverityOK,
			Detail:   "daemon: the daemon decides which tools a turn gets, including the turns Voice runs without tools",
		}}
	case ObeyToolPolicyAutonomous:
		return []Diagnostic{{
			Name:     "obey-tool-policy",
			Severity: SeverityOK,
			Detail:   "autonomous: the daemon decides which tools a turn gets, and a turn with Voice's tools on runs them without asking",
		}}
	case ObeyToolPolicyStrict:
		// Strict refuses every tools-off turn rather than claim tools were off.
		detail := "strict: Obey has no universal tools-off control, so a turn Voice needs without tools is refused instead of running"
		severity := SeverityWarn
		if ObeyStrictToolsOffRouted(cfg) {
			severity = SeverityError
			detail += "; tiered workers route this persona through a private route classifier, which runs a turn without tools, so every conversational turn is refused"
		}
		return []Diagnostic{{
			Name:        "obey-tool-policy",
			Severity:    severity,
			Detail:      detail,
			Remediation: "obey-voice config set obey_tool_policy daemon",
		}}
	}
	return []Diagnostic{{
		Name:        "obey-tool-policy",
		Severity:    SeverityError,
		Detail:      fmt.Sprintf("obey_tool_policy %q is not a policy Voice runs", ObeyToolPolicyOf(cfg)),
		Remediation: "obey-voice config set obey_tool_policy daemon",
	}}
}

// ObeyToolPolicyDetail names the tool policy in one line, for a settings row
// or a notice.
func ObeyToolPolicyDetail(cfg *Config) string {
	if cfg == nil {
		return ""
	}
	switch ObeyToolPolicyOf(cfg) {
	case ObeyToolPolicyStrict:
		return "strict refuses turns Voice runs without tools"
	case ObeyToolPolicyAutonomous:
		return "autonomous runs tools without asking"
	default:
		return fmt.Sprintf("%s delegates tool permissions to the daemon", ObeyToolPolicyOf(cfg))
	}
}
