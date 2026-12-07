package discovery

import (
	"context"
	"strings"
	"sync"

	obey "github.com/Obedience-Corp/obey-go-sdk/pkg/obey"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// ObeyRoute identifies the configuration that produced a snapshot. UIs must
// discard a response if any route field has changed while it was pending.
type ObeyRoute struct {
	Socket     string                `json:"socket"`
	Provider   string                `json:"provider"`
	Model      string                `json:"model"`
	ToolPolicy string                `json:"tool_policy"`
	Providers  *obey.ProviderCatalog `json:"providers,omitempty"`
	Models     *obey.ModelCatalog    `json:"models,omitempty"`
	Readiness  *obey.Readiness       `json:"readiness,omitempty"`
	Problem    string                `json:"problem,omitempty"`
}

// DiscoverObeyRoute reads only the selected daemon. Catalog failure never
// rewrites saved IDs, probes a direct provider, starts a daemon or submits work.
func DiscoverObeyRoute(parent context.Context, cfg *config.Config, refresh bool) ObeyRoute {
	out := ObeyRoute{Socket: cfg.ObeySocket, Provider: cfg.ObeyProvider, Model: cfg.ObeyModel, ToolPolicy: cfg.ObeyToolPolicy}
	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()
	client, err := obey.NewClientFromPath(obey.WithSocket(cfg.ObeySocket))
	if err != nil {
		out.Problem = err.Error()
		return out
	}
	defer client.Close()
	out.Providers, err = client.Providers(ctx)
	if err != nil {
		out.Problem = err.Error()
		return out
	}
	if strings.TrimSpace(cfg.ObeyProvider) == "" {
		return out
	}
	if refresh {
		out.Models, err = client.RefreshModels(ctx, cfg.ObeyProvider)
	} else {
		out.Models, err = client.Models(ctx, cfg.ObeyProvider)
	}
	if err != nil {
		out.Problem = err.Error()
		return out
	}
	policy := obey.ToolPolicyOff
	if cfg.ObeyToolPolicy == "daemon" || cfg.ObeyToolPolicy == "autonomous" {
		policy = obey.ToolPolicyDaemonManaged
	}
	out.Readiness, err = client.Preflight(ctx, obey.PreflightRequest{Provider: cfg.ObeyProvider, Model: cfg.ObeyModel, ToolPolicy: policy})
	if err != nil {
		out.Problem = err.Error()
	}
	return out
}

func discoverObey(ctx context.Context, cfg *config.Config) ProviderInfo {
	client, err := obey.NewClientFromPath()
	info := ProviderInfo{Name: "obey", Available: err == nil}
	if client != nil {
		_ = client.Close()
	}
	if cfg == nil {
		return info
	}
	if model := strings.TrimSpace(cfg.ObeyModel); model != "" {
		info.Models = []string{model}
	}
	// Other backends remain usable without any daemon probe.
	if cfg.BrainProvider != "obey" || !info.Available {
		return info
	}
	for _, id := range obeyCatalog(ctx, cfg) {
		if !containsModel(info.Models, id) {
			info.Models = append(info.Models, id)
		}
	}
	return info
}

// obeyCatalog reads the model ids the selected daemon offers for
// cfg.ObeyProvider. Tests replace it.
var obeyCatalog = func(ctx context.Context, cfg *config.Config) []string {
	route := DiscoverObeyRoute(ctx, cfg, false)
	if route.Models == nil {
		return nil
	}
	ids := make([]string, 0, len(route.Models.Models))
	for _, model := range route.Models.Models {
		ids = append(ids, model.ID)
	}
	return ids
}

func containsModel(models []string, id string) bool {
	for _, model := range models {
		if model == id {
			return true
		}
	}
	return false
}

// ObeyPairs is every model the Obey daemon offers, across its providers.
type ObeyPairs struct {
	// Pairs are "provider/model" in daemon provider order. Model ids may
	// themselves contain "/", so split them with SplitObeyPair.
	Pairs []string
	// Providers are the enabled daemon provider ids, including those whose
	// catalog could not be read.
	Providers []string
}

// obeyProviderModels reads the daemon's providers and each one's models.
// Tests replace it.
var obeyProviderModels = func(ctx context.Context, cfg *config.Config) ([]string, map[string][]string, error) {
	client, err := obey.NewClientFromPath(obey.WithSocket(cfg.ObeySocket))
	if err != nil {
		return nil, nil, err
	}
	defer client.Close()
	catalog, err := client.Providers(ctx)
	if err != nil {
		return nil, nil, err
	}
	var ids []string
	for _, p := range catalog.Providers {
		if p.Enabled {
			ids = append(ids, p.ID)
		}
	}
	models := make(map[string][]string, len(ids))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Go(func() {
			list, err := client.Models(ctx, id)
			if err != nil || list == nil {
				return
			}
			names := make([]string, 0, len(list.Models))
			for _, m := range list.Models {
				names = append(names, m.ID)
			}
			mu.Lock()
			models[id] = names
			mu.Unlock()
		})
	}
	wg.Wait()
	return ids, models, nil
}

// ObeyModelPairs lists every enabled daemon provider's models as
// "provider/model". The providers are read in parallel; one that fails or
// times out contributes no pairs and does not hide the others.
func ObeyModelPairs(ctx context.Context, cfg *config.Config) (ObeyPairs, error) {
	if cfg == nil {
		cfg = &config.Config{}
	}
	ids, models, err := obeyProviderModels(ctx, cfg)
	if err != nil {
		return ObeyPairs{}, err
	}
	out := ObeyPairs{Providers: ids}
	for _, id := range ids {
		for _, model := range models[id] {
			if model = strings.TrimSpace(model); model != "" {
				out.Pairs = append(out.Pairs, id+"/"+model)
			}
		}
	}
	return out, nil
}

// SplitObeyPair splits "provider/model" when the prefix is one of providers.
// A value with no known provider prefix is a bare model id: fx serves ids like
// "anthropic/claude-x", so the first "/" alone does not mark a provider.
func SplitObeyPair(value string, providers []string) (provider, model string) {
	value = strings.TrimSpace(value)
	for _, id := range providers {
		if id != "" && strings.HasPrefix(value, id+"/") && len(value) > len(id)+1 {
			return id, value[len(id)+1:]
		}
	}
	return "", value
}
