package config

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestBuiltinSkillMatchingIsFetchedOnlyWhenUsed(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		cfg  Config
		want bool
	}{
		"built in":        {Config{SkillsEnabled: true, BrainProvider: "ollama", OllamaEmbeddingModel: "builtin"}, true},
		"default brain":   {Config{SkillsEnabled: true, OllamaEmbeddingModel: "Builtin"}, true},
		"an Ollama model": {Config{SkillsEnabled: true, BrainProvider: "ollama", OllamaEmbeddingModel: "nomic-embed-text"}, false},
		"matching off":    {Config{SkillsEnabled: true, BrainProvider: "ollama"}, false},
		"skills off":      {Config{BrainProvider: "ollama", OllamaEmbeddingModel: "builtin"}, false},
		"another brain":   {Config{SkillsEnabled: true, BrainProvider: "claude", OllamaEmbeddingModel: "builtin"}, false},
	} {
		req := DefaultAssetRequest(&c.cfg)
		manifest, err := ManifestFor(&c.cfg, req)
		if err != nil {
			t.Fatal(err)
		}
		if err := manifest.Validate(); err != nil {
			t.Fatal(err)
		}
		has := slices.ContainsFunc(manifest.Assets, func(a Asset) bool { return a.Kind == AssetKindSkills })
		if has != c.want {
			t.Errorf("%s: fetched = %t, want %t", name, has, c.want)
		}
	}
}

func TestSkillMatchingFilesLieInItsFolder(t *testing.T) {
	t.Parallel()
	cfg := &Config{ModelsDir: t.TempDir()}
	for _, f := range SkillMatchingAsset().Files {
		if got := filepath.Dir(filepath.Join(cfg.ModelsDir, filepath.FromSlash(f.Path))); got != SkillMatchingDir(cfg) {
			t.Errorf("%s lies in %s", f.Path, got)
		}
	}
}
