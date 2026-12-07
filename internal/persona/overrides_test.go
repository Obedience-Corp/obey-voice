package persona

import (
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// appConfig is a plain app-level config: no persona applied, the values a
// `config get` would report.
func appConfig() *config.Config {
	return &config.Config{
		AgentName:        "Samantha",
		Persona:          "samantha",
		ActivePersona:    "samantha",
		BrainProvider:    "ollama",
		OllamaModel:      "qwen2.5:14b",
		GrokModel:        "grok-4",
		TTSProvider:      "kokoro",
		TTSVoice:         "af_heart",
		QwenTTSVoice:     "Vivian",
		QwenTTSModelTier: "0.6b",
	}
}

func TestOverriddenKeysMatchesApply(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())

	tests := []struct {
		name    string
		cfg     func() *config.Config
		profile *Profile
		want    []string
	}{
		{
			name:    "nil profile overrides nothing",
			cfg:     appConfig,
			profile: nil,
			want:    nil,
		},
		{
			name:    "empty profile still claims its own identity",
			cfg:     appConfig,
			profile: &Profile{ID: "ada"},
			want:    []string{"active_persona"},
		},
		{
			name: "display name and prompt",
			cfg:  appConfig,
			profile: &Profile{
				ID:          "ada",
				DisplayName: "Ada",
				Prompts:     PromptRefs{Persona: "ada"},
			},
			want: []string{"agent_name", "persona", "active_persona"},
		},
		{
			name: "ollama model routes to ollama_model",
			cfg:  appConfig,
			profile: &Profile{
				ID:    "ada",
				Brain: Brain{Provider: "ollama", Model: "llama3.1"},
			},
			want: []string{"active_persona", "brain_provider", "ollama_model"},
		},
		{
			name: "grok model routes to grok_model",
			cfg:  appConfig,
			profile: &Profile{
				ID:    "ada",
				Brain: Brain{Provider: "grok", Model: "grok-4-fast"},
			},
			want: []string{"active_persona", "brain_provider", "grok_model"},
		},
		{
			name: "cursor model routes to cursor_model",
			cfg:  appConfig,
			profile: &Profile{
				ID:    "ada",
				Brain: Brain{Provider: "cursor", Model: "composer-2.5"},
			},
			want: []string{"active_persona", "brain_provider", "cursor_model"},
		},
		{
			name: "model with no provider follows the config's provider",
			cfg:  appConfig,
			profile: &Profile{
				ID:    "ada",
				Brain: Brain{Model: "llama3.1"},
			},
			want: []string{"active_persona", "ollama_model"},
		},
		{
			name: "claude model routes to claude_model",
			cfg:  appConfig,
			profile: &Profile{
				ID:    "ada",
				Brain: Brain{Provider: "claude", Model: "sonnet"},
			},
			want: []string{"active_persona", "brain_provider", "claude_model"},
		},
		{
			name: "kokoro voice routes to tts_voice",
			cfg:  appConfig,
			profile: &Profile{
				ID:  "ada",
				TTS: TTS{Provider: "kokoro", Voice: "am_michael"},
			},
			want: []string{"active_persona", "tts_provider", "tts_voice"},
		},
		{
			name: "qwen voice and tier route to the qwen keys",
			cfg:  appConfig,
			profile: &Profile{
				ID:  "uncle-fu",
				TTS: TTS{Provider: "qwen3-tts", Voice: "Uncle_Fu", Tier: "1.7b"},
			},
			want: []string{"active_persona", "tts_provider", "qwen_tts_voice", "qwen_tts_model_tier"},
		},
		{
			name: "a tier without qwen is inert",
			cfg:  appConfig,
			profile: &Profile{
				ID:  "ada",
				TTS: TTS{Provider: "kokoro", Voice: "af_sky", Tier: "1.7b"},
			},
			want: []string{"active_persona", "tts_provider", "tts_voice"},
		},
		{
			name: "voice with no provider follows the config's provider",
			cfg: func() *config.Config {
				cfg := appConfig()
				cfg.TTSProvider = "qwen3-tts"
				return cfg
			},
			profile: &Profile{ID: "ada", TTS: TTS{Voice: "Serena"}},
			want:    []string{"active_persona", "qwen_tts_voice"},
		},
		{
			name: "a value identical to the config's is still an override",
			cfg:  appConfig,
			profile: &Profile{
				ID:          "samantha",
				DisplayName: "Samantha",
				TTS:         TTS{Provider: "kokoro", Voice: "af_heart"},
			},
			want: []string{"agent_name", "active_persona", "tts_provider", "tts_voice"},
		},
		{
			name:    "retired job control claims nothing",
			cfg:     appConfig,
			profile: &Profile{ID: "ada", Brain: Brain{JobControl: new(true)}},
			want:    []string{"active_persona"},
		},
		{
			name: "everything at once",
			cfg:  appConfig,
			profile: &Profile{
				ID:          "ada",
				DisplayName: "Ada",
				Brain:       Brain{Provider: "ollama", Model: "llama3.1"},
				TTS:         TTS{Provider: "kokoro", Voice: "af_sky"},
				Prompts:     PromptRefs{Persona: "ada"},
			},
			want: []string{
				"agent_name", "persona", "active_persona",
				"brain_provider", "ollama_model", "tts_provider", "tts_voice",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.cfg()
			before := snapshotRoutes(cfg)

			got := OverriddenKeys(cfg, tt.profile)
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("OverriddenKeys = %v, want %v", got, tt.want)
			}
			if snapshotRoutes(cfg) != before {
				t.Error("OverriddenKeys mutated the config it was asked about")
			}

			// The contract: every reported key is one Apply actually changes,
			// unless the profile happens to write the value already there.
			applied := *cfg
			Apply(&applied, tt.profile)
			reported := map[string]bool{}
			for _, key := range got {
				reported[key] = true
			}
			for _, route := range personaRoutes {
				changed := route.read(cfg) != route.read(&applied)
				if changed && !reported[route.key] {
					t.Errorf("Apply changed %s but OverriddenKeys did not report it", route.key)
				}
			}
		})
	}
}

// snapshotRoutes renders every routed key's value, for a cheap mutation check.
func snapshotRoutes(cfg *config.Config) string {
	var parts []string
	for _, route := range personaRoutes {
		parts = append(parts, route.key+"="+route.read(cfg))
	}
	return strings.Join(parts, "\x00")
}

func TestOverriddenKeysIgnoresAnAlreadyOverlaidConfig(t *testing.T) {
	// Apply is idempotent, so a value-diff implementation would report nothing
	// for a config the persona has already been applied to. The probe-based one
	// still names the keys the persona owns.
	config.SetConfigDirForTest(t, t.TempDir())
	profile := &Profile{
		ID:          "ada",
		DisplayName: "Ada",
		Brain:       Brain{Provider: "ollama", Model: "llama3.1"},
		TTS:         TTS{Provider: "kokoro", Voice: "af_sky"},
	}
	cfg := appConfig()
	Apply(cfg, profile)

	got := OverriddenKeys(cfg, profile)
	want := []string{"agent_name", "active_persona", "brain_provider", "ollama_model", "tts_provider", "tts_voice"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("OverriddenKeys = %v, want %v", got, want)
	}
}

func TestOverridableKeysMatchTheSchema(t *testing.T) {
	// The schema's persona_overridable flag and this routing table describe the
	// same set. If they drift, the Mac app badges the wrong controls.
	var fromSchema []string
	for _, spec := range config.Schema() {
		if spec.PersonaOverridable {
			fromSchema = append(fromSchema, spec.Key)
		}
	}
	fromTable := OverridableKeys()
	sort.Strings(fromSchema)
	sort.Strings(fromTable)
	if strings.Join(fromSchema, ",") != strings.Join(fromTable, ",") {
		t.Errorf("persona_overridable in the schema = %v, routing table = %v", fromSchema, fromTable)
	}
}

func TestMuseSparkModelOverride(t *testing.T) {
	cfg := &config.Config{BrainProvider: "ollama", MuseSparkModel: "default-model"}
	Apply(cfg, &Profile{ID: "muse", Brain: Brain{Provider: "muse-spark", Model: "chosen-model"}})
	if cfg.BrainProvider != "muse-spark" || ModelForProvider(cfg, "muse-spark") != "chosen-model" {
		t.Fatalf("config=%+v", cfg)
	}
}

// A persona's window and compaction model replace Settings' for its brain,
// and only when it sets them.
func TestPersonaContextWindowAndCompactModel(t *testing.T) {
	base := func() *config.Config {
		return &config.Config{BrainProvider: "ollama", OllamaNumCtx: 131072, ContinuityNumCtxCeil: 131072, CompactModel: "settings:1b"}
	}
	inherit := base()
	Apply(inherit, &Profile{ID: "a"})
	if inherit.OllamaNumCtx != 131072 || inherit.ContinuityNumCtxCeil != 131072 || inherit.CompactModel != "settings:1b" {
		t.Fatalf("a persona without the fields changed the window: %+v", inherit)
	}
	if keys := strings.Join(OverriddenKeys(base(), &Profile{ID: "a"}), ","); strings.Contains(keys, "num_ctx") || strings.Contains(keys, "compact_model") {
		t.Fatalf("overridden without the fields: %s", keys)
	}

	window := config.ConversationMemoryModelMax
	p := &Profile{ID: "b", Brain: Brain{ContextWindow: &window, CompactModel: "persona:1b"}}
	own := base()
	Apply(own, p)
	if own.OllamaNumCtx != 0 || own.ContinuityNumCtxCeil != 0 || own.CompactModel != "persona:1b" {
		t.Fatalf("the persona's own values were not applied: %+v", own)
	}
	keys := OverriddenKeys(base(), p)
	for _, want := range []string{"ollama_num_ctx", "continuity_num_ctx_ceil", "compact_model"} {
		if !slices.Contains(keys, want) {
			t.Fatalf("OverriddenKeys = %v, missing %s", keys, want)
		}
	}
}

func TestPersonaContextWindowMustBeOffered(t *testing.T) {
	window := 50000
	p := &Profile{Schema: Schema, ID: "c", DisplayName: "C", Prompts: PromptRefs{Persona: "c"}, Brain: Brain{ContextWindow: &window}}
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "context_window") {
		t.Fatalf("Validate = %v", err)
	}
}
