package cmd

import (
	"fmt"
	"strings"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// personaWorkDiags says, for every persona, who runs its background work:
// its own backend and model, the worker, or nobody because it works inline,
// and why. Read-only.
func personaWorkDiags(cfg *config.Config) []config.Diagnostic {
	if cfg == nil {
		return nil
	}
	profiles, err := persona.List()
	if err != nil {
		return nil
	}
	var diags []config.Diagnostic
	for _, p := range profiles {
		if p == nil {
			continue
		}
		bound := cfg.Clone()
		persona.Apply(bound, p)
		diags = append(diags, workDiag(p.ID, bound))
		diags = append(diags, personaObeyToolPolicyDiag(p.ID, cfg, bound)...)
	}
	return diags
}

// personaObeyToolPolicyDiag reports a persona that selects Obey while the
// installation's own brain is another provider. The installation's check
// already covers its own provider, so this only speaks for the personas that
// choose Obey on their own.
func personaObeyToolPolicyDiag(id string, installed, bound *config.Config) []config.Diagnostic {
	if installed == nil || bound == nil {
		return nil
	}
	if config.ObeyBrainSelected(installed) || !config.ObeyBrainSelected(bound) {
		return nil
	}
	diags := config.DiagnoseObeyToolPolicy(bound)
	for i := range diags {
		diags[i].Name = "obey-tool-policy persona " + id
	}
	return diags
}

func workDiag(id string, cfg *config.Config) config.Diagnostic {
	d := config.Diagnostic{Name: "work persona " + id, Severity: config.SeverityOK}
	reason := config.WorkReason(cfg)
	provider := strings.ToLower(strings.TrimSpace(cfg.BrainProvider))
	if provider == "" {
		provider = "ollama"
	}
	switch {
	case config.WorkOf(cfg) == config.WorkInline:
		if refused := config.InlineWorkRefused(cfg); refused != nil {
			d.Severity = config.SeverityWarn
			d.Detail = workerDetail(cfg) + "; " + reason + ", but " + refused.Error()
			d.Remediation = fmt.Sprintf("obey-voice persona edit %s --work worker, or use the advisory worker policy", id)
			break
		}
		d.Detail = "it does its work in the conversation and hands none to background jobs; " + reason
		if !cfg.VoiceToolsEnabled {
			d.Detail += "; voice_tools_enabled is off, so it has no tools"
		}
	case config.WorkOf(cfg) == config.WorkOwn && cfg.VoiceWorkEnabled && brain.IsHosted(provider):
		d.Detail = workerDetail(cfg) + "; " + reason + ", but voice_work_enabled keeps a hosted persona's work on the local worker"
	case config.WorkOf(cfg) == config.WorkOwn:
		hosted := brain.IsHosted(provider)
		d.Detail = fmt.Sprintf("its own %s (%s) does it%s; %s", provider, modelLabel(config.BrainModelFor(cfg, provider)), ownCapLabel(cfg, hosted), reason)
		closed := config.OwnWorkTiersClosed(cfg)
		switch {
		case config.OwnWorkStrict(cfg) && !brain.WorkerCapabilitiesFor(provider).ToolCallMediation.Supported:
			d.Severity = config.SeverityWarn
			d.Detail += "; refused under the strict worker policy"
			d.Remediation = fmt.Sprintf("obey-voice persona edit %s --work worker, or use the advisory worker policy", id)
		case closed != nil:
			d.Severity = config.SeverityWarn
			d.Detail += "; refused: " + closed.Error()
			d.Remediation = "enable a worker tier, or switch Workers Settings to legacy mode"
		case hosted && cfg.VoiceWorkerJobBudget == config.UnlimitedJobBudget && !tieredWork(cfg):
			d.Severity = config.SeverityWarn
			d.Remediation = "set voice_worker_job_budget to a number of seconds, or to 0 for the 15-minute default"
		}
	default:
		d.Detail = workerDetail(cfg) + "; " + reason
	}
	if cfg.VoiceWorkersDisabled {
		d.Detail += " (background workers are off)"
	}
	return d
}

func workerDetail(cfg *config.Config) string {
	if cfg.VoiceWorkers != nil && cfg.VoiceWorkers.Mode == config.WorkerModeTiered {
		return "the worker tiers do it"
	}
	provider := config.VoiceWorkerProviderOf(cfg)
	model := config.BrainModelFor(config.WorkerBrainConfig(cfg), provider)
	return fmt.Sprintf("the worker %s (%s) does it", provider, modelLabel(model))
}

func tieredWork(cfg *config.Config) bool {
	return cfg.VoiceWorkers != nil && cfg.VoiceWorkers.Mode == config.WorkerModeTiered
}

// ownCapLabel is how long the persona's own jobs may run.
func ownCapLabel(cfg *config.Config, hosted bool) string {
	label := ""
	switch {
	case cfg.VoiceWorkerJobBudget > 0:
		label = fmt.Sprintf(" for up to %ds", cfg.VoiceWorkerJobBudget)
	case hosted && cfg.VoiceWorkerJobBudget == config.UnlimitedJobBudget && !tieredWork(cfg):
		return " with no time limit (voice_worker_job_budget is -1)"
	case hosted && cfg.VoiceWorkerJobBudget != config.UnlimitedJobBudget:
		label = fmt.Sprintf(" for up to %d minutes", config.DefaultHostedOwnJobBudget/60)
	}
	// A local own job has no tier limit; a hosted one keeps the tier's runtime.
	if tieredWork(cfg) && hosted {
		if label == "" {
			return " within its tier's runtime"
		}
		return label + " or its tier's runtime if shorter"
	}
	return label
}

func modelLabel(model string) string {
	if strings.TrimSpace(model) == "" {
		return "default model"
	}
	return model
}
