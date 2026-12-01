package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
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
		"cache": DefaultCacheDir(), "old models": ProductModelsDir(),
	} {
		// The test home's own folder is named for Obey Voice; what matters is
		// the part a product decides.
		own := strings.Contains(dir, filepath.Join("voice", "nora")) || strings.Contains(dir, filepath.Join(".cache", "nora"))
		obeys := strings.Contains(dir, filepath.Join("voice", "obey-voice")) || strings.Contains(dir, filepath.Join(".cache", "obey-voice"))
		if !own || obeys {
			t.Errorf("%s = %s, want the product's own", what, dir)
		}
	}
	// Downloaded models are the exception: every product shares Obey Voice's
	// folder, and the defaults that hold model paths point into it.
	if want := filepath.Join(osHomeDir(), ".cache", AppSlug, "models"); DefaultModelsDir() != want {
		t.Errorf("models = %s, want the shared %s", DefaultModelsDir(), want)
	}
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

func productPrompt(name string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("schema: obey-voice.prompt.v1\nprompt:\n  name: " + name + "\n  kind: persona\n  system_prompt: |-\n    You are {agent_name}.\n")}
}

// A product arrives configured: its defaults sit above the built-in ones, and
// what the user sets still wins.
func TestProductDefaultsSitUnderTheUsersSettings(t *testing.T) {
	SetProductForTest(t, Product{
		Name: "Nora", Slug: "nora",
		Personas: fstest.MapFS{}, DefaultPersona: "nora", Prompts: fstest.MapFS{"persona.yaml": productPrompt("nora")},
		Defaults: map[string]any{"name_summon_enabled": true, "vad_silence_duration": 1.25, "tts_provider": "openai-speech"},
	})
	dir := t.TempDir()
	SetConfigDirForTest(t, dir)
	t.Setenv("TTS_PROVIDER", "")

	for name, cfg := range map[string]*Config{"Defaults": Defaults(), "a load with no file": mustLoad(t)} {
		if !cfg.NameSummonEnabled || cfg.VADSilenceDuration != 1.25 || cfg.TTSProvider != "openai-speech" {
			t.Errorf("%s: summon=%v silence=%v tts=%q, want the product's defaults", name, cfg.NameSummonEnabled, cfg.VADSilenceDuration, cfg.TTSProvider)
		}
		// The starting persona, and what stands in before its profile is applied.
		if cfg.ActivePersona != "nora" || cfg.Persona != "nora" || cfg.AgentName != "Nora" {
			t.Errorf("%s: active=%q persona=%q agent=%q", name, cfg.ActivePersona, cfg.Persona, cfg.AgentName)
		}
		// A key the product did not mention keeps the built-in default.
		if cfg.VADPreRollMS != 300 {
			t.Errorf("%s: vad_pre_roll_ms = %d", name, cfg.VADPreRollMS)
		}
	}

	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("vad_silence_duration: 0.5\nname_summon_enabled: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := mustLoad(t)
	if cfg.VADSilenceDuration != 0.5 || cfg.NameSummonEnabled || cfg.TTSProvider != "openai-speech" {
		t.Errorf("with the user's file: silence=%v summon=%v tts=%q", cfg.VADSilenceDuration, cfg.NameSummonEnabled, cfg.TTSProvider)
	}
	if got := Defaults(); got.VADSilenceDuration != 1.25 {
		t.Errorf("Defaults read the user's file: %v", got.VADSilenceDuration)
	}
}

func mustLoad(t *testing.T) *Config {
	t.Helper()
	cfg, err := LoadWithoutHooks()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestProductDefaultsAndCastThatCannotBeUsed(t *testing.T) {
	cast := fstest.MapFS{}
	prompts := fstest.MapFS{"persona.yaml": productPrompt("nora")}
	for why, p := range map[string]Product{
		"a default for a key that does not exist": {Name: "Nora", Slug: "nora", Defaults: map[string]any{"no_such_key": 1}},
		"the starting persona as a plain default": {Name: "Nora", Slug: "nora", Defaults: map[string]any{"active_persona": "nora"}},
		"a cast with no starting persona":         {Name: "Nora", Slug: "nora", Personas: cast, Prompts: prompts},
		"a starting persona with no cast":         {Name: "Nora", Slug: "nora", DefaultPersona: "nora"},
		"a cast with no prompt documents":         {Name: "Nora", Slug: "nora", Personas: cast, DefaultPersona: "nora"},
	} {
		if _, err := p.normalized(); err == nil {
			t.Errorf("%s: accepted", why)
		}
	}
}

// Obey Voice's own defaults are what they were: the product layer adds
// nothing when no product is set.
func TestNoProductLeavesTheDefaultsAlone(t *testing.T) {
	cfg := Defaults()
	if cfg.ActivePersona != "obey" || cfg.Persona != "obey" || cfg.AgentName != "Obey" || cfg.NameSummonEnabled {
		t.Errorf("active=%q persona=%q agent=%q summon=%v", cfg.ActivePersona, cfg.Persona, cfg.AgentName, cfg.NameSummonEnabled)
	}
}

// A product default is a choice, not an absence of one. The loader has steps
// that rewrite a setting nobody declared, and they once turned a product's
// echo cancellation off while `config get` still printed the product's value:
// name summon was then refused and the assistant answered everything.
func TestProductDefaultsAreNotRewrittenAsIfNobodySetThem(t *testing.T) {
	SetProductForTest(t, Product{Name: "Nora", Slug: "nora", Defaults: map[string]any{
		"voice_frontend": VoiceFrontendWebRTC, "name_summon_enabled": true, "ollama_num_batch": 256,
	}})
	dir := t.TempDir()
	SetConfigDirForTest(t, dir)
	for name, cfg := range map[string]*Config{"Defaults": Defaults(), "a load with no file": mustLoad(t)} {
		if VoiceFrontendOf(cfg) != VoiceFrontendWebRTC || NameSummonSelfTriggerRisk(cfg) {
			t.Errorf("%s: voice front end = %q, want the product's", name, VoiceFrontendOf(cfg))
		}
		// With webrtc chosen by the product, the threshold follows it as it
		// does for a user who chose webrtc.
		if cfg.BargeInVADThreshold != WebRTCBargeInVADThreshold {
			t.Errorf("%s: barge-in threshold = %v", name, cfg.BargeInVADThreshold)
		}
		if !cfg.OllamaNumBatchExplicit {
			t.Errorf("%s: the product's batch size was treated as nobody's choice", name)
		}
	}
	// The user's own file still wins over the product.
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("voice_frontend: off\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := VoiceFrontendOf(mustLoad(t)); got != VoiceFrontendOff {
		t.Errorf("with voice_frontend: off in the user's file, loaded %q", got)
	}
}

// Without a product, the older setting still decides, as before.
func TestVoiceFrontEndMigrationIsUnchangedWithoutAProduct(t *testing.T) {
	SetConfigDirForTest(t, t.TempDir())
	if got := VoiceFrontendOf(mustLoad(t)); got != VoiceFrontendOff {
		t.Errorf("Obey Voice with nothing set: %q", got)
	}
	if got := VoiceFrontendOf(Defaults()); got != VoiceFrontendOff {
		t.Errorf("Obey Voice's defaults: %q", got)
	}
}
