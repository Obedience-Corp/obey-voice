package config

import (
	"fmt"
	"os"

	"github.com/spf13/viper"
)

// afterLoad is optional post-processing (persona ensure/apply). Set via
// SetAfterLoad; persona package registers itself from init.
var afterLoad func(*Config) error

// SetAfterLoad registers a hook invoked at the end of Load (after unlock).
// Used by the persona package to migrate/apply active persona profiles.
//
// This is a process-wide side effect of loading config, and it is load-bearing
// for the CLI: persona application happens here and nowhere else. A library
// consumer that never wants a persona overlaid on its config should call
// LoadWithout instead of trying to unregister the hook — unregistering would
// change behaviour for every other caller in the process.
func SetAfterLoad(fn func(*Config) error) {
	afterLoad = fn
}

// LoadWithoutHooks reads configuration exactly as Load does but skips the
// after-load hook.
//
// It exists for embedders. The hook is registered from an init function in the
// persona package, so merely importing something that transitively imports
// persona opts a host into persona application it may not want. Load remains the
// CLI's entry point and its behaviour is unchanged.
func LoadWithoutHooks() (*Config, error) {
	return loadLocked()
}

// Load reads configuration from disk and environment.
func Load() (*Config, error) {
	cfg, err := loadLocked()
	if err != nil {
		return nil, err
	}
	if afterLoad != nil {
		if err := afterLoad(cfg); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

// LoadRaw reads configuration from disk and environment without the
// afterLoad persona overlay, so it never writes migration files and cannot
// fail on persona state. Read-only discovery (`obey-voice paths`) uses it to
// resolve effective directories on installs Load would refuse or mutate.
func LoadRaw() (*Config, error) {
	return loadLocked()
}

// loadLocked reads and unmarshals config while holding mu.
func loadLocked() (*Config, error) {
	mu.Lock()
	defer mu.Unlock()
	// From here on the install root is in use; see SetProduct.
	configRead.Store(true)

	v.SetConfigFile(configFile)
	v.SetConfigType("yaml")

	for key := range envBindings {
		// Multiple names per key: viper takes the first one that is set, which
		// is what makes the documented binding outrank a compatibility alias.
		_ = v.BindEnv(append([]string{key}, envNamesFor(key)...)...)
	}

	// Read config file (missing file is OK — use defaults)
	if err := v.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			if !os.IsNotExist(err) {
				return nil, fmt.Errorf("reading config: %w", err)
			}
		}
	}
	if raw, err := os.ReadFile(configFile); err == nil {
		if doc, parseErr := migrationYAMLDocument(raw); parseErr == nil {
			if node := mappingValue(doc.Content[0], "voice_workers"); node != nil {
				if err := validateWorkerYAML(node); err != nil {
					return nil, fmt.Errorf("parsing voice_workers: %w", err)
				}
			}
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	if cfg.VoiceWorkers != nil {
		if err := cfg.VoiceWorkers.Validate(); err != nil {
			return nil, fmt.Errorf("parsing voice_workers: %w", err)
		}
	}
	finishLoad(&cfg, v, ollamaChosen(v), func(key string) bool {
		if v.InConfig(key) || productDeclares(key) {
			return true
		}
		_, _, fromEnv := envValueFor(key)
		return fromEnv
	})
	return &cfg, nil
}

// productDeclares reports whether the running product's own defaults name
// key. A product default is a deliberate choice, like a line in the config
// file, and not a value nobody picked: the steps in finishLoad that only act
// on an undeclared key (the voice front-end migration, for one, which would
// otherwise replace a product's voice_frontend with what an older setting
// says) must leave it alone.
func productDeclares(key string) bool {
	_, ok := CurrentProduct().Defaults[key]
	return ok
}

// finishLoad is everything a load does to cfg after unmarshalling: provider
// defaults, derived fields, clamps and the voice front-end migrations. Load
// and Defaults both end here, so the two cannot drift apart.
//
// declared reports whether a key was named in the config file, in a bound
// environment variable, or in the running product's defaults
// (productDeclares). chosen is ollamaChosen's answer; vp is only consulted
// when chosen is true.
func finishLoad(cfg *Config, vp *viper.Viper, chosen bool, declared func(key string) bool) {
	applyOllamaDefaults(cfg, vp, chosen)
	cfg.OpenAISpeechExternal = declared("openai_speech_url") || declared("openai_speech_model")
	cfg.ToolCommandTimeout = ClampToolCommandTimeout(cfg.ToolCommandTimeout)
	cfg.OllamaNumBatch = ClampOllamaNumBatch(cfg.OllamaNumBatch, cfg.OllamaNumCtx)
	cfg.OllamaNumBatchExplicit = declared("ollama_num_batch")
	resolveVoiceFrontendMigration(declared, cfg)
	resolveBargeInVADThresholdMigration(declared, cfg)
}

// Defaults returns a new Config holding Obey Voice's built-in defaults and
// nothing else. It is the starting point for a program that embeds the agent
// and states its own settings in code:
//
//	cfg := config.Defaults()
//	cfg.OllamaModel = "..."
//
// The result is what LoadWithoutHooks returns on a machine with no config file
// and none of the environment variables a load honours set.
//
// It does not read the config file, apply any environment variable that sets a
// config key, run the after-load hook (so no persona is overlaid), or touch
// the state Load, Get and Set share. It may be called from several goroutines
// at once, and every call returns a value of its own.
//
// Two defaults are paths under the user's home directory, so they follow the
// machine and its HOME: ModelsDir and WhisperCPPModelPath, both below
// DefaultModelsDir. Nothing is created or read there.
//
// Everything else in this package that reports a location (ConfigDir,
// PromptsDir, SkillsDir and the rest) still answers for the install on this
// machine; Defaults does not change that.
//
// Defaults panics if the built-in defaults do not fit Config, which is a bug
// in this package and not something a caller can cause.
func Defaults() *Config {
	vp := viper.New()
	setDefaults(vp)
	var cfg Config
	if err := vp.Unmarshal(&cfg); err != nil {
		panic(fmt.Sprintf("config: built-in defaults do not fit Config: %v", err))
	}
	if cfg.VoiceWorkers != nil {
		if err := cfg.VoiceWorkers.Validate(); err != nil {
			panic(fmt.Sprintf("config: built-in voice_workers default is invalid: %v", err))
		}
	}
	finishLoad(&cfg, vp, false, productDeclares)
	return &cfg
}
