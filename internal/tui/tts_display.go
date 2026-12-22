package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	managedqwen "github.com/Obedience-Corp/obey-voice/pkg/voiceagent/qwen"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// activeTTSProvider returns the normalized provider name shown by the TUI.
// An empty provider is the config default: Kokoro.
func activeTTSProvider(cfg *config.Config) string {
	if cfg == nil || strings.TrimSpace(cfg.TTSProvider) == "" {
		return "kokoro"
	}
	return strings.ToLower(strings.TrimSpace(cfg.TTSProvider))
}

// ttsModelLabel returns a compact model description suitable for a status chip.
// Qwen is configured with a directory, so the final path component is the most
// useful display value while keeping the badge readable.
func ttsModelLabel(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	return ttsModelLabelForProvider(activeTTSProvider(cfg), cfg)
}

func ttsModelLabelForProvider(provider string, cfg *config.Config) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "kokoro":
		return "managed"
	case "qwen3-tts":
		if cfg == nil {
			return "unset"
		}
		// Speech on another computer: this host owns no model, so reporting a
		// missing local package here would be alarming and wrong.
		if config.TTSPlaceOf(cfg) == config.TTSPlaceLAN {
			if host := speechHostLabel(cfg.TTSWorkerURL); host != "" {
				return "speech worker " + host
			}
			return "speech worker (no address)"
		}
		// Managed selection (empty binary/model) prefers native package when present.
		if qwenManagedNativeReady(cfg) {
			tier := strings.TrimSpace(cfg.QwenTTSModelTier)
			if tier == "" {
				tier = managedqwen.DefaultModelTier
			}
			return "native " + tier
		}
		model := strings.TrimSpace(cfg.QwenTTSModel)
		if managedqwen.UseManaged(cfg.QwenTTSBinary, model) {
			return "native package (not installed)"
		}
		if model == "" {
			return "unset"
		}
		return filepath.Base(filepath.Clean(model))
	case config.OpenAISpeechProviderName:
		return config.OpenAISpeechModel(cfg)
	case config.Drama3ProviderName:
		return "native"
	default:
		return "unconfigured"
	}
}

func ttsBinaryLabel(cfg *config.Config) string {
	if cfg == nil {
		return "managed worker"
	}
	if config.TTSPlaceOf(cfg) == config.TTSPlaceLAN {
		return "another computer"
	}
	if qwenManagedNativeReady(cfg) {
		return "native worker"
	}
	if managedqwen.UseManaged(cfg.QwenTTSBinary, cfg.QwenTTSModel) {
		return "native worker (not installed)"
	}
	binary := strings.TrimSpace(cfg.QwenTTSBinary)
	return filepath.Base(filepath.Clean(binary))
}

// qwenManagedNativeReady is true when config is the managed (empty path) Qwen
// selection and a native package is installed under models_dir.
func qwenManagedNativeReady(cfg *config.Config) bool {
	if cfg == nil || !managedqwen.UseManaged(cfg.QwenTTSBinary, cfg.QwenTTSModel) {
		return false
	}
	return managedqwen.NativeInstalled(config.ModelsDirFrom(cfg))
}

// ttsBadgeLabel is used on the launcher and conversation header so the active
// TTS engine remains visible outside Settings.
func ttsBadgeLabel(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	return "tts " + activeTTSProvider(cfg) + ttsPlaceSuffix(cfg) + " · " + ttsModelLabel(cfg) + " · " + ttsVoiceModeLabel(cfg) + " · " + ttsEffectiveVoiceLabel(cfg)
}

// ttsPlaceSuffix marks the chip only when speech leaves this computer. A
// single-machine install is the overwhelming case and says nothing extra: the
// chip earns its width by reporting the surprising state, not the normal one.
func ttsPlaceSuffix(cfg *config.Config) string {
	if cfg == nil || !strings.EqualFold(activeTTSProvider(cfg), "qwen3-tts") {
		return ""
	}
	if config.TTSPlaceOf(cfg) != config.TTSPlaceLAN {
		return ""
	}
	if host := speechHostLabel(cfg.TTSWorkerURL); host != "" {
		return " (lan " + host + ")"
	}
	return " (lan)"
}

func ttsProviderDetail(spec tts.ProviderSpec, cfg *config.Config) string {
	switch strings.ToLower(strings.TrimSpace(spec.Name)) {
	case "kokoro":
		return "managed model · static voices · " + ttsEffectiveVoiceLabelForProvider("kokoro", cfg)
	case "qwen3-tts":
		return "model " + ttsModelLabelForProvider("qwen3-tts", cfg) + " · " + ttsBinaryLabel(cfg) + " · " + ttsVoiceModeLabelForProvider("qwen3-tts", cfg) + " · " + ttsEffectiveVoiceLabelForProvider("qwen3-tts", cfg)
	case config.Audio8ProviderName:
		// Listed whether or not the export is downloaded, like qwen3-tts; the
		// row says so rather than implying it can speak here.
		if !tts.Audio8Installed(cfg) {
			return spec.Description + " · export not installed under models_dir/audio8-tts"
		}
		if n := len(config.Audio8RegisteredVoiceNames(config.ModelsDirFrom(cfg))); n > 0 {
			return fmt.Sprintf("%s · %d registered", spec.Description, n)
		}
		return spec.Description
	case config.OpenAISpeechProviderName:
		return config.OpenAISpeechModel(cfg) + " at " + config.OpenAISpeechURL(cfg) + " · voice " + config.TTSVoiceFor(cfg, config.OpenAISpeechProviderName)
	case config.Drama3ProviderName:
		if missing := config.Drama3Missing(config.ModelsDirFrom(cfg)); missing != "" {
			return spec.Description + " · " + missing + " not installed"
		}
		return fmt.Sprintf("%s · %d registered", spec.Description, len(config.Drama3RegisteredVoiceNames(config.ModelsDirFrom(cfg))))
	default:
		return spec.Description
	}
}

func ttsVoiceModeLabel(cfg *config.Config) string {
	return ttsVoiceModeLabelForProvider(activeTTSProvider(cfg), cfg)
}

func ttsVoiceModeLabelForProvider(provider string, cfg *config.Config) string {
	if strings.EqualFold(strings.TrimSpace(provider), "qwen3-tts") {
		if cfg == nil || strings.TrimSpace(cfg.QwenTTSMode) == "" {
			if cfg != nil && managedqwen.UseManaged(cfg.QwenTTSBinary, cfg.QwenTTSModel) {
				return "mode customvoice"
			}
			return "mode unverified/default"
		}
		return "mode " + strings.TrimSpace(cfg.QwenTTSMode)
	}
	return "mode static"
}

func ttsEffectiveVoiceLabel(cfg *config.Config) string {
	return ttsEffectiveVoiceLabelForProvider(activeTTSProvider(cfg), cfg)
}

func ttsEffectiveVoiceLabelForProvider(provider string, cfg *config.Config) string {
	if strings.EqualFold(strings.TrimSpace(provider), "qwen3-tts") {
		if cfg != nil && strings.TrimSpace(cfg.QwenTTSVoice) != "" {
			return "voice " + strings.TrimSpace(cfg.QwenTTSVoice)
		}
		if cfg != nil && managedqwen.UseManaged(cfg.QwenTTSBinary, cfg.QwenTTSModel) {
			return "voice " + managedqwen.DefaultVoice
		}
		return "voice model-native default"
	}
	voice := config.TTSVoiceFor(cfg, provider)
	if voice == "" && strings.EqualFold(strings.TrimSpace(provider), config.Drama3ProviderName) {
		return "voice not chosen"
	}
	if voice == "" {
		voice = config.DefaultKokoroVoice // what an unset tts_voice speaks as
	}
	return "voice " + voice
}

func ttsVoiceSelectionStatus(cfg *config.Config) string {
	if strings.EqualFold(activeTTSProvider(cfg), "qwen3-tts") {
		if qwenManagedNativeReady(cfg) {
			return "Native package has no browsable presets on disk; open Qwen tab or re-run ensure"
		}
		if cfg == nil || managedqwen.UseManaged(cfg.QwenTTSBinary, cfg.QwenTTSModel) {
			return "Qwen preset voices are not installed; open Settings → Voice or Qwen and install"
		}
		return "Qwen voice controls are not verified by this worker; leave qwen_tts_mode/voice/language/instruction/reference settings empty and use the model-native default."
	}
	return "No browsable voices for the active TTS provider."
}
