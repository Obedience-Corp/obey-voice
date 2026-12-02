package discovery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func fakeExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// stubCatalogs puts pi and obey on PATH and records which catalogs were read.
func stubCatalogs(t *testing.T) *[]string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("PI_BIN", fakeExecutable(t, dir, "pi"))
	t.Setenv("OBEY_PI_BIN", "")
	fakeExecutable(t, dir, "obey")

	var reads []string
	prevPi, prevObey := piCatalog, obeyCatalog
	piCatalog = func(context.Context, string) ([]string, error) {
		reads = append(reads, "pi")
		return []string{"pi-model-a", "pi-model-b"}, nil
	}
	obeyCatalog = func(_ context.Context, cfg *config.Config) []string {
		reads = append(reads, "obey:"+cfg.ObeyProvider)
		return []string{"daemon-model-a"}
	}
	t.Cleanup(func() { piCatalog, obeyCatalog = prevPi, prevObey })
	return &reads
}

func byName(providers []ProviderInfo) map[string]ProviderInfo {
	out := make(map[string]ProviderInfo, len(providers))
	for _, p := range providers {
		out[p.Name] = p
	}
	return out
}

func notBrainConfig() *config.Config {
	return &config.Config{BrainProvider: "ollama", OllamaHost: "http://127.0.0.1:1", PiModel: "saved-pi", ObeyProvider: "daemon-profile", ObeyModel: "saved-obey"}
}

func TestProviderCatalogsListPiWhenAnotherProviderIsTheBrain(t *testing.T) {
	reads := stubCatalogs(t)
	cfg := notBrainConfig()

	got := byName(DiscoverProviderCatalogs(t.Context(), cfg))

	if p := got["pi"]; !p.Available || !slices.Equal(p.Models, []string{"default", "saved-pi", "pi-model-a", "pi-model-b"}) {
		t.Errorf("pi = %+v", p)
	}
	if !slices.Equal(*reads, []string{"pi"}) {
		t.Errorf("catalogs read = %v, want only pi: obey's spans every daemon provider and loads on its own", *reads)
	}
	if cfg.BrainProvider != "ollama" {
		t.Errorf("catalog scan changed the saved brain to %q", cfg.BrainProvider)
	}
}

func TestSharedScanStillSkipsCatalogsOfProvidersThatAreNotTheBrain(t *testing.T) {
	reads := stubCatalogs(t)

	got := byName(DiscoverProvidersContext(t.Context(), notBrainConfig()))

	if len(*reads) != 0 {
		t.Fatalf("shared scan read catalogs %v for providers that are not the brain", *reads)
	}
	if p := got["pi"]; !slices.Equal(p.Models, []string{"default", "saved-pi"}) {
		t.Errorf("pi = %+v", p)
	}
	if o := got["obey"]; !slices.Equal(o.Models, []string{"saved-obey"}) {
		t.Errorf("obey = %+v", o)
	}
}

func TestObeyModelPairsSpanEveryDaemonProvider(t *testing.T) {
	prev := obeyProviderModels
	t.Cleanup(func() { obeyProviderModels = prev })
	obeyProviderModels = func(context.Context, *config.Config) ([]string, map[string][]string, error) {
		// "slow" timed out: it is still a known provider, with no pairs.
		return []string{"local", "router", "slow"}, map[string][]string{
			"local":  {"small:1b", "org/tuned:7b"},
			"router": {"vendor/model-x"},
		}, nil
	}

	got, err := ObeyModelPairs(t.Context(), &config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"local/small:1b", "local/org/tuned:7b", "router/vendor/model-x"}; !slices.Equal(got.Pairs, want) {
		t.Errorf("pairs = %v, want %v", got.Pairs, want)
	}
	if want := []string{"local", "router", "slow"}; !slices.Equal(got.Providers, want) {
		t.Errorf("providers = %v, want %v", got.Providers, want)
	}

	obeyProviderModels = func(context.Context, *config.Config) ([]string, map[string][]string, error) {
		return nil, nil, errors.New("daemon not running")
	}
	if _, err := ObeyModelPairs(t.Context(), &config.Config{}); err == nil {
		t.Error("a daemon that cannot answer reported no error")
	}
}

func TestSplitObeyPairOnlySplitsAKnownDaemonProvider(t *testing.T) {
	providers := []string{"local", "router"}
	for _, tc := range []struct{ in, provider, model string }{
		{"router/vendor/model-x", "router", "vendor/model-x"},
		{"local/org/tuned:7b", "local", "org/tuned:7b"},
		{"vendor/model-x", "", "vendor/model-x"},
		{"plain-model", "", "plain-model"},
		{"router/", "", "router/"},
	} {
		provider, model := SplitObeyPair(tc.in, providers)
		if provider != tc.provider || model != tc.model {
			t.Errorf("SplitObeyPair(%q) = %q, %q; want %q, %q", tc.in, provider, model, tc.provider, tc.model)
		}
	}
}
