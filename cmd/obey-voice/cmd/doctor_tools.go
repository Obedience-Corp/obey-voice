package cmd

import (
	"fmt"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// installToolDiags is customToolDiags for this install.
func installToolDiags(cfg *config.Config) []config.Diagnostic {
	return customToolDiags(cfg, brain.CustomToolsFor())
}

// customToolDiags says which product and folder tools loaded, and which
// files did not and why. Read-only: it loads the tools and runs none.
func customToolDiags(cfg *config.Config, custom *brain.CustomTools) []config.Diagnostic {
	provider := strings.ToLower(strings.TrimSpace(cfg.BrainProvider))
	if provider != "" && provider != "ollama" {
		return nil
	}
	d := config.Diagnostic{Name: "custom-tools", Severity: config.SeverityOK}
	var names []string
	for _, tool := range custom.Tools() {
		names = append(names, tool.Name)
	}
	d.Detail = fmt.Sprintf("none (tools folder %s)", custom.Dir())
	if len(names) > 0 {
		d.Detail = fmt.Sprintf("%d loaded: %s (tools folder %s)", len(names), strings.Join(names, ", "), custom.Dir())
	}
	if problems := custom.Problems(); len(problems) > 0 {
		d.Severity = config.SeverityWarn
		var failed []string
		for _, problem := range problems {
			failed = append(failed, problem.Source+": "+problem.Reason)
		}
		d.Detail += "; not loaded: " + strings.Join(failed, "; ")
		d.Remediation = fmt.Sprintf("fix or remove what is listed, then check with '%s tools'", config.CurrentProduct().Command)
	}
	return []config.Diagnostic{d}
}
