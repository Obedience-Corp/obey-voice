package discovery

import (
	"context"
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
		return []string{"grok-4.7", "qwen3:14b"}, nil
	}
	obeyCatalog = func(_ context.Context, cfg *config.Config) []string {
		reads = append(reads, "obey:"+cfg.ObeyProvider)
		return []string{"daemon-model-a", "daemon-model-b"}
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

func TestProviderCatalogsListPiAndObeyWhenAnotherProviderIsTheBrain(t *testing.T) {
	reads := stubCatalogs(t)
	cfg := &config.Config{BrainProvider: "ollama", OllamaHost: "http://127.0.0.1:1", PiModel: "saved-pi", ObeyProvider: "daemon-profile", ObeyModel: "saved-obey"}

	got := byName(DiscoverProviderCatalogs(t.Context(), cfg))

	if p := got["pi"]; !p.Available || !slices.Equal(p.Models, []string{"default", "saved-pi", "grok-4.7", "qwen3:14b"}) {
		t.Errorf("pi = %+v", p)
	}
	if o := got["obey"]; !o.Available || !slices.Equal(o.Models, []string{"saved-obey", "daemon-model-a", "daemon-model-b"}) {
		t.Errorf("obey = %+v", o)
	}
	if !slices.Contains(*reads, "obey:daemon-profile") {
		t.Errorf("obey catalog read for the wrong daemon provider: %v", *reads)
	}
	if cfg.BrainProvider != "ollama" {
		t.Errorf("catalog scan changed the saved brain to %q", cfg.BrainProvider)
	}
}

func TestSharedScanStillSkipsCatalogsOfProvidersThatAreNotTheBrain(t *testing.T) {
	reads := stubCatalogs(t)
	cfg := &config.Config{BrainProvider: "ollama", OllamaHost: "http://127.0.0.1:1", PiModel: "saved-pi", ObeyProvider: "daemon-profile", ObeyModel: "saved-obey"}

	got := byName(DiscoverProvidersContext(t.Context(), cfg))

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
