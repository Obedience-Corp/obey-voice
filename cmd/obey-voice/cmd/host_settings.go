//go:build !integration

package cmd

import (
	"errors"
	"maps"
	"os/exec"
	"slices"
	"strings"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// hostSettings is this computer's settings, for its devices.
func hostSettings() *host.Settings {
	return &host.Settings{List: listHostSettings, Change: changeHostSettings}
}

func listHostSettings() (host.SettingsList, error) {
	// Raw settings: a loaded config has the active persona's choices over them.
	cfg, err := config.LoadRaw()
	if err != nil {
		return host.SettingsList{}, err
	}
	same := personaChoices(cfg, nil)
	out := host.SettingsList{Settings: []host.Setting{}, Brain: same.Brain, Voice: same.Voice, Tiers: workersTiered(cfg)}
	if config.WorkerSelected(cfg) {
		out.Worker = host.BrainChoice{Provider: config.VoiceWorkerProviderOf(cfg), Model: listedModel(strings.TrimSpace(cfg.VoiceWorkerModel))}
	}
	values := config.Values()
	for _, spec := range config.SchemaFor(cfg) {
		if !remoteSettingAllowed(spec) {
			continue
		}
		value := values[spec.Key]
		setting := host.Setting{
			Key: spec.Key, Type: string(spec.Type), Group: spec.Group, Title: spec.Title, Help: spec.Help, Unit: spec.Unit,
			Min: spec.Min, Max: spec.Max, Default: spec.Default, Value: value.Value,
			Fixed: value.Source == config.SourceEnv, Personas: spec.PersonaOverridable,
		}
		for _, option := range spec.Enum {
			setting.Options = append(setting.Options, host.SettingOption{
				Value: option, Title: optionTitle(cfg, spec, option), Note: optionNote(cfg, spec.Key, option),
			})
		}
		out.Settings = append(out.Settings, setting)
	}
	return out, nil
}

func workersTiered(cfg *config.Config) bool {
	return cfg.VoiceWorkers != nil && cfg.VoiceWorkers.Mode == config.WorkerModeTiered
}

func optionTitle(cfg *config.Config, spec config.KeySpec, option string) string {
	if title := spec.EnumLabels[option]; title != "" {
		return title
	}
	switch spec.Key {
	case "brain_provider", "voice_worker_provider":
		return brainTitles[option]
	case "tts_provider", "voice_fallback_provider":
		if title := speechTitle(cfg, option); title != option {
			return title
		}
	}
	return ""
}

func optionNote(cfg *config.Config, key, option string) string {
	if key != "stt_provider" {
		return ""
	}
	return config.STTEnvironmentGap(option, cfg, config.ModelsDirFrom(cfg), exec.LookPath).Detail
}

func changeHostSettings(change host.SettingsChange) error {
	cfg, err := config.LoadRaw()
	if err != nil {
		return err
	}
	var writes []config.KeyWrite
	write := func(key string, value any) { writes = append(writes, config.KeyWrite{Key: key, Value: value}) }

	for _, key := range slices.Sorted(maps.Keys(change.Set)) {
		spec, ok := config.SpecFor(key)
		if !ok || !remoteSettingAllowed(spec) {
			return badChange("the setting %q is changed on the computer", key)
		}
		value := change.Set[key]
		if value == nil {
			value = spec.Default
		}
		write(spec.Key, value)
		if spec.Key == "stt_provider" {
			provider, _ := value.(string)
			// How the engine before this one worked may be nothing this one can do.
			if _, set := change.Set["stt_mode"]; !set {
				if _, err := config.NormalizeSTTWithMode(provider, cfg.STTMode); err != nil {
					write("stt_mode", "")
				}
			}
		}
	}
	if b := change.Brain; b != nil {
		more, err := brainWrites(cfg, *b)
		if err != nil {
			return err
		}
		writes = append(writes, more...)
	}
	if v := change.Voice; v != nil {
		if v.Provider == "" {
			return badChange("a voice needs a speech engine")
		}
		if err := validateTTSProvider(v.Provider); err != nil {
			return deviceRefusal(err)
		}
		if err := validateVoiceForProvider(v.Provider, v.Voice); err != nil {
			return deviceRefusal(err)
		}
		write("tts_provider", v.Provider)
		write(config.TTSVoiceKeyFor(v.Provider), v.Voice)
	}
	if w := change.Worker; w != nil {
		if w.Provider != "" && !config.WorkerProviderAllowed(w.Provider) {
			return badChange("workers cannot use %q", w.Provider)
		}
		model := strings.TrimSpace(w.Model)
		if w.Provider == "" || model == "default" {
			model = ""
		}
		write("voice_worker_provider", w.Provider)
		write("voice_worker_model", model)
	}
	if len(writes) == 0 {
		return nil
	}
	err = config.SetKeyFileValues(writes)
	if refused, ok := errors.AsType[*config.SetError](err); ok && refused.Code == config.CodeInvalidValue {
		return badChange("%s", refused.Message)
	}
	return err
}

func brainWrites(cfg *config.Config, b host.BrainChoice) ([]config.KeyWrite, error) {
	if !slices.ContainsFunc(brain.Providers(), func(s brain.ProviderSpec) bool { return s.Name == b.Provider }) {
		return nil, badChange("this computer cannot run models with %q", b.Provider)
	}
	model := strings.TrimSpace(b.Model)
	if model == "default" && (b.Provider == "claude" || b.Provider == "muse-spark") {
		model = ""
	}
	writes := []config.KeyWrite{
		{Key: "brain_provider", Value: b.Provider},
		{Key: strings.ReplaceAll(b.Provider, "-", "_") + "_model", Value: model},
	}
	switch b.Provider {
	case "obey":
		writes = append(writes, config.KeyWrite{Key: "obey_provider", Value: b.ObeyProvider})
	case "ollama":
		// As in the terminal's settings: a local model has no tools of its own.
		if cfg.BrainProvider != "ollama" {
			writes = append(writes, config.KeyWrite{Key: "voice_tools_enabled", Value: true})
		}
	}
	return writes, nil
}
