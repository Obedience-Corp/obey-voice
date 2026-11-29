package config

import (
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

// clearConfigEnv unsets, for the test, every environment variable a load
// honours. Empty counts as unset everywhere the loader looks: viper ignores an
// empty bound variable, and envValueFor and the direct os.Getenv checks all
// compare against "".
func clearConfigEnv(t *testing.T) {
	t.Helper()
	for key := range envBindings {
		for _, name := range envNamesFor(key) {
			t.Setenv(name, "")
		}
	}
}

// diffConfigFields names the top-level Config fields that differ, so a failed
// whole-struct comparison says where to look.
func diffConfigFields(a, b *Config) []string {
	var out []string
	av, bv := reflect.ValueOf(*a), reflect.ValueOf(*b)
	for i := 0; i < av.NumField(); i++ {
		if !reflect.DeepEqual(av.Field(i).Interface(), bv.Field(i).Interface()) {
			out = append(out, av.Type().Field(i).Name)
		}
	}
	return out
}

func TestDefaultsIgnoresConfigFileAndEnvironment(t *testing.T) {
	clearConfigEnv(t)
	baseline := Defaults()

	dir := t.TempDir()
	SetConfigDirForTest(t, dir)
	file := "tts_voice: from_file\nvoice_frontend_enabled: true\nollama_num_ctx: 4096\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	// OLLAMA_MODEL reaches a load through viper's binding. The others also
	// decide derived fields through direct environment checks after
	// unmarshalling, which a fresh viper alone would not shut out.
	t.Setenv("OLLAMA_MODEL", "from-env")
	t.Setenv("BRAIN_PROVIDER", "ollama")
	t.Setenv("OPENAI_SPEECH_URL", "http://env.invalid/v1")
	t.Setenv("OLLAMA_NUM_BATCH", "64")

	// The file and the environment are live: a load sees every one of them.
	loaded, err := LoadWithoutHooks()
	if err != nil {
		t.Fatalf("LoadWithoutHooks: %v", err)
	}
	if loaded.TTSVoice != "from_file" || loaded.VoiceFrontend != VoiceFrontendNLMS || loaded.OllamaNumCtx != 4096 {
		t.Fatalf("load did not read the config file: tts_voice=%q voice_frontend=%q ollama_num_ctx=%d",
			loaded.TTSVoice, loaded.VoiceFrontend, loaded.OllamaNumCtx)
	}
	if loaded.OllamaModel != "from-env" || !loaded.OpenAISpeechExternal || !loaded.OllamaNumBatchExplicit || loaded.OllamaNumBatch != 64 {
		t.Fatalf("load did not read the environment: ollama_model=%q speech_external=%v num_batch=%d explicit=%v",
			loaded.OllamaModel, loaded.OpenAISpeechExternal, loaded.OllamaNumBatch, loaded.OllamaNumBatchExplicit)
	}

	got := Defaults()
	if got.TTSVoice != DefaultKokoroVoice {
		t.Errorf("TTSVoice = %q, want the default %q", got.TTSVoice, DefaultKokoroVoice)
	}
	if got.VoiceFrontendEnabled || got.VoiceFrontend != VoiceFrontendOff {
		t.Errorf("voice front-end = enabled %v, %q; want false, %q", got.VoiceFrontendEnabled, got.VoiceFrontend, VoiceFrontendOff)
	}
	if got.OllamaNumCtx != 32768 {
		t.Errorf("OllamaNumCtx = %d, want the default 32768", got.OllamaNumCtx)
	}
	if got.OllamaModel != "" {
		t.Errorf("OllamaModel = %q, want empty", got.OllamaModel)
	}
	if got.OpenAISpeechURL != DefaultOpenAISpeechURL || got.OpenAISpeechExternal {
		t.Errorf("OpenAI speech = %q, external %v; want %q, false", got.OpenAISpeechURL, got.OpenAISpeechExternal, DefaultOpenAISpeechURL)
	}
	if got.OllamaNumBatch != 128 || got.OllamaNumBatchExplicit {
		t.Errorf("OllamaNumBatch = %d, explicit %v; want 128, false", got.OllamaNumBatch, got.OllamaNumBatchExplicit)
	}
	if !reflect.DeepEqual(got, baseline) {
		t.Errorf("Defaults changed once a config file and environment were present; fields: %v", diffConfigFields(got, baseline))
	}
}

func TestDefaultsEqualsLoadWithNoFileAndNoEnvironment(t *testing.T) {
	clearConfigEnv(t)
	SetConfigDirForTest(t, t.TempDir())

	loaded, err := LoadWithoutHooks()
	if err != nil {
		t.Fatalf("LoadWithoutHooks: %v", err)
	}
	got := Defaults()
	// No field is excluded. The home-derived paths agree too, because both
	// sides take them from DefaultModelsDir in the same process.
	if !reflect.DeepEqual(got, loaded) {
		t.Fatalf("Defaults differs from a load with no file and no environment; fields: %v", diffConfigFields(got, loaded))
	}
	if got.TTSProvider == "" || got.BrainProvider == "" || got.ModelsDir == "" {
		t.Fatalf("defaults look empty: tts_provider=%q brain_provider=%q models_dir=%q", got.TTSProvider, got.BrainProvider, got.ModelsDir)
	}
}

func TestDefaultsReturnsIndependentValues(t *testing.T) {
	clearConfigEnv(t)
	want := Defaults()

	first := Defaults()
	first.TTSVoice = "changed"
	first.OllamaNumCtx = 1
	first.STTCustomWords = append(first.STTCustomWords, "changed")
	first.NameSummonAliases = append(first.NameSummonAliases, "changed")
	first.SkillsDisabled = append(first.SkillsDisabled, "changed")
	first.Meeting.Dir = "changed"

	second := Defaults()
	if first == second {
		t.Fatal("two calls returned the same pointer")
	}
	if !reflect.DeepEqual(second, want) {
		t.Fatalf("changing one result changed the next; fields: %v", diffConfigFields(second, want))
	}
}

func TestDefaultsIsSafeForConcurrentCalls(t *testing.T) {
	clearConfigEnv(t)
	SetConfigDirForTest(t, t.TempDir())
	want := Defaults()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				got := Defaults()
				if !reflect.DeepEqual(got, want) {
					t.Errorf("concurrent Defaults differs; fields: %v", diffConfigFields(got, want))
				}
				got.STTCustomWords = append(got.STTCustomWords, "changed")
				// Loads share the package's own viper; Defaults must not.
				if _, err := LoadWithoutHooks(); err != nil {
					t.Errorf("LoadWithoutHooks: %v", err)
				}
			}
		}()
	}
	wg.Wait()
}
