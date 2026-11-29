package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestObeyVoiceIsTheProductUntilAnotherIsSet(t *testing.T) {
	running := CurrentProduct()
	if running.Name != AppName || running.Slug != AppSlug || running.Command != AppSlug || !IsObeyVoice() {
		t.Fatalf("product at start = %+v", running)
	}
	if !strings.HasSuffix(DefaultCacheDir(), filepath.Join(".cache", "obey-voice")) {
		t.Fatalf("cache = %s", DefaultCacheDir())
	}
}

func TestProductOwnsItsDirectories(t *testing.T) {
	SetProductForTest(t, Product{Name: " Nora ", Slug: "nora"})
	running := CurrentProduct()
	if running.Name != "Nora" || running.Command != "nora" || IsObeyVoice() {
		t.Fatalf("product = %+v", running)
	}
	for what, dir := range map[string]string{
		"install root": ConfigDir(), "config file": ConfigFile(), "personas": PersonasDir(),
		"cache": DefaultCacheDir(), "models": DefaultModelsDir(),
	} {
		// The test home's own folder is named for Obey Voice; what matters is
		// the part a product decides.
		own := strings.Contains(dir, filepath.Join("voice", "nora")) || strings.Contains(dir, filepath.Join(".cache", "nora"))
		obeys := strings.Contains(dir, filepath.Join("voice", "obey-voice")) || strings.Contains(dir, filepath.Join(".cache", "obey-voice"))
		if !own || obeys {
			t.Errorf("%s = %s, want the product's own", what, dir)
		}
	}
	// The defaults that hold paths have to move too, or a product would keep
	// its models in Obey Voice's cache while reading settings from its own.
	cfg := Defaults()
	if cfg.ModelsDir != DefaultModelsDir() || !strings.HasPrefix(cfg.WhisperCPPModelPath, DefaultModelsDir()) {
		t.Errorf("models_dir default = %s, whisper = %s", cfg.ModelsDir, cfg.WhisperCPPModelPath)
	}
	loaded, err := LoadWithoutHooks()
	if err != nil || loaded.ModelsDir != DefaultModelsDir() {
		t.Errorf("loaded models_dir = %v (%v)", loaded, err)
	}
	for _, spec := range Schema() {
		if spec.Key == "models_dir" && spec.Default != DefaultModelsDir() {
			t.Errorf("schema models_dir default = %v", spec.Default)
		}
	}
}

func TestSetProductForTestPutsObeyVoiceBack(t *testing.T) {
	before := ConfigDir()
	t.Run("as another product", func(t *testing.T) {
		SetProductForTest(t, Product{Name: "Nora", Slug: "nora"})
		if ConfigDir() == before {
			t.Fatal("the install root did not move")
		}
	})
	if ConfigDir() != before || !IsObeyVoice() {
		t.Fatalf("after the test: %s as %+v", ConfigDir(), CurrentProduct())
	}
}

func TestProductNamesThatCannotBeUsed(t *testing.T) {
	for why, p := range map[string]Product{
		"no name":              {Slug: "nora"},
		"no slug":              {Name: "Nora"},
		"slug with a slash":    {Name: "Nora", Slug: "nora/x"},
		"slug that climbs":     {Name: "Nora", Slug: ".."},
		"slug in capitals":     {Name: "Nora", Slug: "Nora"},
		"slug with a space":    {Name: "Nora", Slug: "nora voice"},
		"slug from a digit":    {Name: "Nora", Slug: "9nora"},
		"command of two words": {Name: "Nora", Slug: "nora", Command: "nora voice"},
		"command with a path":  {Name: "Nora", Slug: "nora", Command: "bin/nora"},
	} {
		if _, err := p.normalized(); err == nil {
			t.Errorf("%s: %+v was accepted", why, p)
		}
	}
	if got, err := (Product{Name: "Nora", Slug: "nora-2", Command: "nora", Tagline: " answers to its name "}).normalized(); err != nil || got.Tagline != "answers to its name" {
		t.Errorf("a usable product: %+v, %v", got, err)
	}
}

// The two refusals that keep one install from being split across two places.
func TestSetProductIsOnceAndBeforeAnyConfigIsRead(t *testing.T) {
	mu.Lock()
	origProduct, origSet, origDir, origFile, origViper, origRead := product.Load(), productSet, configDir, configFile, v, configRead.Load()
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		product.Store(origProduct)
		productSet, configDir, configFile, v = origSet, origDir, origFile, origViper
		configRead.Store(origRead)
	})
	reset := func(read bool) {
		mu.Lock()
		defer mu.Unlock()
		product.Store(&obeyVoice)
		productSet = false
		configRead.Store(read)
	}

	reset(false)
	if err := SetProduct(Product{Name: "Nora"}); err == nil || !IsObeyVoice() {
		t.Fatalf("an unusable product was set: %v", err)
	}
	if err := SetProduct(Product{Name: "Nora", Slug: "nora"}); err != nil || CurrentProduct().Slug != "nora" {
		t.Fatalf("SetProduct = %v, product %+v", err, CurrentProduct())
	}
	if err := SetProduct(Product{Name: "Juno", Slug: "juno"}); err == nil || CurrentProduct().Slug != "nora" {
		t.Fatalf("a second product replaced the first: %v, %+v", err, CurrentProduct())
	}

	reset(false)
	SetConfigDirForTest(t, t.TempDir())
	if _, err := LoadWithoutHooks(); err != nil {
		t.Fatal(err)
	}
	if err := SetProduct(Product{Name: "Nora", Slug: "nora"}); err == nil || !strings.Contains(err.Error(), "before any config is read") || !IsObeyVoice() {
		t.Fatalf("SetProduct after a load = %v, product %+v", err, CurrentProduct())
	}
}
