package discovery

import (
	"context"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/Obedience-Corp/cursor-agent-go/pkg/cursor"
	"github.com/lancekrogers/grok-go-sdk/pkg/grok"
	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// ProviderInfo describes an available brain provider.
type ProviderInfo struct {
	Name      string
	Available bool
	Models    []string
	// WorkerModels contains verified completion+tools models from the worker's
	// Ollama endpoint. Nil means unavailable; an empty slice means none qualify.
	WorkerModels []string
	// ModelsPending marks a provider whose model list was left out of a
	// startup scan and is read on demand with DiscoverProvider.
	ModelsPending bool
}

// ForWorkers preserves other providers' catalogs and restricts Ollama choices
// to verified tool-capable models, including when its worker uses another host.
func (p ProviderInfo) ForWorkers() ProviderInfo {
	if strings.EqualFold(p.Name, "ollama") {
		p.Available = p.WorkerModels != nil
		p.Models = p.WorkerModels
	}
	return p
}

// probeTimeout caps each network/subprocess probe so a wedged provider cannot
// stall discovery.
var probeTimeout = defaultProbeTimeout

const defaultProbeTimeout = 3 * time.Second

// SetProbeTimeoutForTest changes how long a probe may take until the test ends.
// A stand-in CLI can need longer than the default on a busy computer.
func SetProbeTimeoutForTest(t interface{ Cleanup(func()) }, limit time.Duration) {
	was := probeTimeout
	probeTimeout = limit
	t.Cleanup(func() { probeTimeout = was })
}

// DiscoverProviders probes the system for available brain providers.
func DiscoverProviders(cfg *config.Config) []ProviderInfo {
	return DiscoverProvidersContext(context.Background(), cfg)
}

// DiscoverProvidersStartup is the scan the TUI runs on launch. It skips the
// model listings that start a CLI and cost up to a second (Claude and Muse);
// those providers are reported with ModelsPending set, and DiscoverProvider
// reads the list when a screen needs it.
func DiscoverProvidersStartup(cfg *config.Config) []ProviderInfo {
	ctx := context.Background()
	specs := brain.Providers()
	out := make([]ProviderInfo, 0, len(specs))
	for _, spec := range specs {
		switch spec.Name {
		case "claude":
			out = append(out, claudeWithoutModels(cfg))
			continue
		case "muse-spark":
			out = append(out, museSparkWithoutModels(cfg))
			continue
		}
		out = append(out, probeProvider(ctx, cfg, spec.Name))
	}
	return out
}

// DiscoverProvidersContext is DiscoverProviders with caller-owned cancellation:
// the probes stop when ctx is done, so a UI that opens a form can abandon the
// scan when the form closes. Providers are always reported (a failed probe is
// an unavailable provider, not a missing row).
func DiscoverProvidersContext(ctx context.Context, cfg *config.Config) []ProviderInfo {
	specs := brain.Providers()
	out := make([]ProviderInfo, 0, len(specs))
	for _, spec := range specs {
		out = append(out, probeProvider(ctx, cfg, spec.Name))
	}
	return out
}

// DiscoverProviderCatalogs is the persona form's scan. Pi reads its catalog
// only for the active brain, which hid it from a persona that picks pi over
// the app's brain, so pi is probed as though it were the brain. Obey's catalog
// spans every daemon provider and is too slow for this scan; see
// ObeyModelPairs. Muse is left pending: starting it can have macOS ask about
// the keychain, so its models are read only for a persona that picks it.
func DiscoverProviderCatalogs(ctx context.Context, cfg *config.Config) []ProviderInfo {
	specs := brain.Providers()
	out := make([]ProviderInfo, 0, len(specs))
	for _, spec := range specs {
		if spec.Name == "muse-spark" {
			out = append(out, museSparkWithoutModels(cfg))
			continue
		}
		probeCfg := cfg
		if cfg != nil && spec.Name == "pi" {
			probeCfg = cfg.Clone()
			probeCfg.BrainProvider = spec.Name
		}
		out = append(out, probeProvider(ctx, probeCfg, spec.Name))
	}
	return out
}

// DiscoverProvider probes one brain provider, as DiscoverProvidersContext
// does for each.
func DiscoverProvider(ctx context.Context, cfg *config.Config, name string) ProviderInfo {
	return probeProvider(ctx, cfg, name)
}

func probeProvider(ctx context.Context, cfg *config.Config, name string) ProviderInfo {
	switch name {
	case "muse-spark":
		return discoverMuseSpark(ctx, cfg)
	case "claude":
		return discoverClaude(ctx, cfg)
	case "cursor":
		return discoverCursor(ctx)
	case "obey":
		return discoverObey(ctx, cfg)
	case "pi":
		return discoverPi(ctx, cfg)
	case "codex":
		return discoverCodex(ctx)
	case "grok":
		return discoverGrok(ctx)
	case "ollama":
		return discoverOllama(ctx, cfg)
	default:
		return ProviderInfo{Name: name}
	}
}

// discoverClaude lists "default", then the models the installed claude CLI
// reports, then the saved claude_model if the CLI did not report it. A CLI that
// cannot answer (too old, signed out, too slow) leaves "default" and the saved
// model. Nothing is cached: what "default" resolves to can change.
func discoverClaude(parent context.Context, cfg *config.Config) ProviderInfo {
	return claudeProviderInfo(parent, cfg, true)
}

// claudeWithoutModels reports Claude's availability and the saved model without
// starting the CLI.
func claudeWithoutModels(cfg *config.Config) ProviderInfo {
	info := claudeProviderInfo(context.Background(), cfg, false)
	info.ModelsPending = info.Available
	return info
}

func claudeProviderInfo(parent context.Context, cfg *config.Config, list bool) ProviderInfo {
	info := ProviderInfo{Name: "claude", Models: []string{"default"}}
	if _, err := exec.LookPath("claude"); err == nil {
		info.Available = true
		if list && parent.Err() == nil {
			ctx, cancel := context.WithTimeout(parent, probeTimeout)
			reported, err := brain.ClaudeModels(ctx, cfg)
			cancel()
			if err == nil {
				for _, model := range reported {
					info.Models = appendModel(info.Models, model)
				}
			}
		}
	}
	if cfg != nil {
		info.Models = appendModel(info.Models, cfg.ClaudeModel)
	}
	return info
}

// appendModel adds model unless it is blank or already listed in any case.
func appendModel(models []string, model string) []string {
	model = strings.TrimSpace(model)
	if model == "" {
		return models
	}
	for _, listed := range models {
		if strings.EqualFold(listed, model) {
			return models
		}
	}
	return append(models, model)
}

func discoverCursor(parent context.Context) ProviderInfo {
	info := ProviderInfo{Name: "cursor"}

	binPath, err := cursor.LocateBinary()
	if err != nil {
		return info
	}
	info.Available = true

	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()

	models, err := cursor.NewClient(binPath).Models(ctx)
	if err != nil {
		info.Models = []string{"default"}
		return info
	}
	for _, mod := range models {
		info.Models = append(info.Models, mod.ID)
	}
	if len(info.Models) == 0 {
		info.Models = []string{"default"}
	}

	return info
}

func discoverGrok(parent context.Context) ProviderInfo {
	info := ProviderInfo{Name: "grok"}

	binPath, err := grok.LocateBinary()
	if err != nil {
		return info
	}
	info.Available = true

	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()

	models, err := grok.NewClient(binPath).Models(ctx)
	if err != nil {
		info.Models = []string{"default"}
		return info
	}
	for _, mod := range models {
		info.Models = append(info.Models, mod.ID)
	}
	if len(info.Models) == 0 {
		info.Models = []string{"default"}
	}

	return info
}

func discoverOllama(parent context.Context, cfg *config.Config) ProviderInfo {
	info := ProviderInfo{Name: "ollama"}
	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()
	workerHost := strings.TrimSpace(cfg.VoiceWorkerOllamaHost)
	base, err := url.Parse(cfg.OllamaHost)
	var names []string
	if err == nil {
		client := api.NewClient(base, http.DefaultClient)
		if resp, listErr := client.List(ctx); listErr == nil {
			info.Available = true
			for _, m := range resp.Models {
				names = append(names, m.Name)
				info.Models = append(info.Models, strings.TrimSuffix(m.Name, ":latest"))
			}
			if workerHost == "" || workerHost == cfg.OllamaHost {
				info.WorkerModels = ollamaWorkerModels(ctx, client, names)
				return info
			}
		}
	}
	if workerHost != "" && workerHost != cfg.OllamaHost {
		if workerBase, parseErr := url.Parse(workerHost); parseErr == nil {
			client := api.NewClient(workerBase, http.DefaultClient)
			if resp, listErr := client.List(ctx); listErr == nil {
				names = nil
				for _, m := range resp.Models {
					names = append(names, m.Name)
				}
				info.WorkerModels = ollamaWorkerModels(ctx, client, names)
			}
		}
	}
	return info
}
