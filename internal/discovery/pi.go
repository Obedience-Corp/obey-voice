package discovery

import (
	"context"
	"strings"

	"github.com/Obedience-Corp/pi-go-sdk/pkg/pi"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// discoverPi reports whether the pi CLI is installed and, when pi is the
// selected brain, the models it offers. The catalog probe starts a short-lived
// pi process, so it is skipped unless pi is actually answering.
func discoverPi(ctx context.Context, cfg *config.Config) ProviderInfo {
	info := ProviderInfo{Name: "pi"}

	bin, err := pi.LocateBinary()
	if err != nil {
		return info
	}
	info.Available = true
	info.Models = []string{"default"}
	if cfg != nil {
		info.Models = appendModel(info.Models, strings.TrimSpace(cfg.PiModel))
	}
	if cfg == nil || strings.TrimSpace(cfg.BrainProvider) != "pi" {
		return info
	}

	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	models, err := pi.NewClient(bin).AvailableModels(probeCtx)
	if err != nil {
		return info
	}
	for _, model := range models {
		info.Models = appendModel(info.Models, model.ID)
	}
	return info
}
