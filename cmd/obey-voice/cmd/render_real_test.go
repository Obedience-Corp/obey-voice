//go:build !integration

package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/render"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func chapteredManifest() render.RenderManifest {
	return render.RenderManifest{
		Schema: render.RenderSchema, Source: "book.epub", SourceFormat: render.FormatEPUB, SampleRate: 24000,
		Segments: []render.ManifestSegment{
			{Index: 1, ID: "ch1", Output: "001-one.wav", DurationMS: 10, Status: render.StatusComplete},
			{Index: 2, ID: "ch2", Output: "002-two.wav", DurationMS: 15, Status: render.StatusSkipped},
			{Index: 3, ID: "ch3", Status: render.StatusFailed},
		},
	}
}

func runFinishRender(t *testing.T, opts render.Options, renderErr error) (string, error) {
	t.Helper()
	cmd := &cobra.Command{}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	err := finishRender(cmd, opts, chapteredManifest(), nil, renderReport{outputKey: "output_dir", output: opts.OutDir}, renderErr, nil)
	return buf.String(), err
}

// TestFinishRenderChapteredPartialFailure locks failure-path persistence: a
// render error must still write the manifest (so the run is resumable) and be
// returned alongside the summary.
func TestFinishRenderChapteredPartialFailure(t *testing.T) {
	dir := t.TempDir()
	opts := render.Options{Input: "book.epub", OutDir: dir, Format: render.FormatEPUB, JSON: true}
	sentinel := errors.New("chapter failed")

	out, err := runFinishRender(t, opts, sentinel)
	if !errors.Is(err, sentinel) {
		t.Fatalf("finishRender() error = %v, want the render error passed through", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "manifest.json")); statErr != nil {
		t.Errorf("manifest not persisted on partial failure: %v", statErr)
	}
	var got map[string]any
	if jsonErr := json.Unmarshal([]byte(out), &got); jsonErr != nil {
		t.Fatalf("summary is not JSON: %v\n%s", jsonErr, out)
	}
	if got["failed"] != 1.0 || got["completed"] != 1.0 {
		t.Errorf("summary counts = failed %v completed %v, want 1/1", got["failed"], got["completed"])
	}
}

// TestFinishRenderChapteredJSONSummary locks the chaptered --json contract
// (key set and values) and the persisted manifest side effect: source_format
// survives and CreatedAt is stamped as RFC3339.
func TestFinishRenderChapteredJSONSummary(t *testing.T) {
	dir := t.TempDir()
	opts := render.Options{Input: "book.epub", OutDir: dir, Format: render.FormatEPUB, JSON: true}

	out, err := runFinishRender(t, opts, nil)
	if err != nil {
		t.Fatalf("finishRender() error = %v", err)
	}

	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("summary is not JSON: %v\n%s", err, out)
	}
	want := map[string]any{
		"output_dir":  dir,
		"manifest":    filepath.Join(dir, "manifest.json"),
		"segments":    3.0,
		"completed":   1.0,
		"skipped":     1.0,
		"failed":      1.0,
		"encoded":     nil,
		"sample_rate": 24000.0,
		"duration_ms": 25.0,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("--json summary drifted.\n got: %#v\nwant: %#v", got, want)
	}

	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("read persisted manifest: %v", err)
	}
	var persisted render.RenderManifest
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatalf("persisted manifest is not valid JSON: %v", err)
	}
	if persisted.SourceFormat != render.FormatEPUB || persisted.Source != "book.epub" {
		t.Errorf("persisted source = %q/%q, want book.epub/epub", persisted.Source, persisted.SourceFormat)
	}
	if _, err := time.Parse(time.RFC3339, persisted.CreatedAt); err != nil {
		t.Errorf("persisted created_at %q is not RFC3339: %v", persisted.CreatedAt, err)
	}
	if len(persisted.Segments) != 3 || persisted.Segments[0].Output != "001-one.wav" {
		t.Errorf("persisted segments = %+v, want the render manifest unchanged", persisted.Segments)
	}
}

func TestSynthIdentityIncludesEffectiveVoiceAndSpeed(t *testing.T) {
	base := synthIdentityFor(&config.Config{
		TTSProvider: "kokoro",
		TTSVoice:    "af_heart",
		SpeechSpeed: 1,
	})
	if !strings.Contains(base, "voice=af_heart") || !strings.Contains(base, "speed=1") {
		t.Fatalf("identity = %q, want effective voice and speed", base)
	}

	revoice := synthIdentityFor(&config.Config{TTSProvider: "kokoro", TTSVoice: "af_bella", SpeechSpeed: 1})
	if revoice == base {
		t.Fatal("changing the effective config voice must change the synth identity")
	}

	respeed := synthIdentityFor(&config.Config{TTSProvider: "kokoro", TTSVoice: "af_heart", SpeechSpeed: 0.95})
	if respeed == base {
		t.Fatal("changing the effective config speed must change the synth identity")
	}
}

func TestSynthIdentityIncludesQwenModelAndBinary(t *testing.T) {
	base := synthIdentityFor(&config.Config{
		TTSProvider:   "qwen3-tts",
		TTSVoice:      "af_heart",
		SpeechSpeed:   0.95,
		QwenTTSModel:  "/models/qwen-a",
		QwenTTSBinary: "/bin/qwen3-tts-cli",
	})
	if !strings.Contains(base, "model=/models/qwen-a") || !strings.Contains(base, "binary=/bin/qwen3-tts-cli") {
		t.Fatalf("identity = %q, want Qwen model and binary", base)
	}
	if strings.Contains(base, "voice=") || strings.Contains(base, "speed=") {
		t.Fatalf("identity = %q, want unused Qwen voice/speed omitted", base)
	}

	modelChanged := synthIdentityFor(&config.Config{TTSProvider: "qwen3-tts", QwenTTSModel: "/models/qwen-b", QwenTTSBinary: "/bin/qwen3-tts-cli"})
	if modelChanged == base {
		t.Fatal("changing the Qwen model must change the synth identity")
	}

	binaryChanged := synthIdentityFor(&config.Config{TTSProvider: "qwen3-tts", QwenTTSModel: "/models/qwen-a", QwenTTSBinary: "/bin/other-qwen"})
	if binaryChanged == base {
		t.Fatal("changing the Qwen binary must change the synth identity")
	}
}

func TestSynthIdentityMigratesLegacyQwenDefaultToManaged(t *testing.T) {
	legacy := synthIdentityFor(&config.Config{TTSProvider: "qwen3-tts", QwenTTSBinary: "qwen3-tts-cli"})
	managed := synthIdentityFor(&config.Config{TTSProvider: "qwen3-tts"})
	if legacy != managed {
		t.Fatalf("legacy managed identity = %q, new managed identity = %q", legacy, managed)
	}
	if strings.Contains(legacy, "binary=qwen3-tts-cli") {
		t.Fatalf("managed identity retained external binary: %q", legacy)
	}
}

func TestSynthIdentityIncludesQwenVoiceControlsAndReferenceContent(t *testing.T) {
	ref := filepath.Join(t.TempDir(), "reference.wav")
	if err := os.WriteFile(ref, []byte("reference-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := synthIdentityFor(&config.Config{
		TTSProvider:           "qwen3-tts",
		QwenTTSModel:          "/models/qwen-a",
		QwenTTSBinary:         "/bin/qwen3-tts-cli",
		QwenTTSMode:           "customvoice",
		QwenTTSVoice:          "vivian",
		QwenTTSLanguage:       "English",
		QwenTTSInstruction:    "calm and precise",
		QwenTTSReferenceAudio: ref,
		QwenTTSReferenceText:  "reference transcript",
		QwenTTSConsent:        true,
	})
	for _, want := range []string{
		"mode=customvoice", "voice=vivian", "language=English",
		"instruction-sha256=", "reference-audio-sha256=", "reference-text-sha256=", "consent=true",
	} {
		if !strings.Contains(base, want) {
			t.Errorf("identity = %q, want %q", base, want)
		}
	}

	changed := []struct {
		name   string
		mutate func(*config.Config)
	}{
		{"mode", func(cfg *config.Config) { cfg.QwenTTSMode = "voicedesign" }},
		{"voice", func(cfg *config.Config) { cfg.QwenTTSVoice = "serena" }},
		{"language", func(cfg *config.Config) { cfg.QwenTTSLanguage = "Chinese" }},
		{"instruction", func(cfg *config.Config) { cfg.QwenTTSInstruction = "bright and warm" }},
		{"reference text", func(cfg *config.Config) { cfg.QwenTTSReferenceText = "different transcript" }},
		{"consent", func(cfg *config.Config) { cfg.QwenTTSConsent = false }},
	}
	for _, tc := range changed {
		mutated := config.Config{
			TTSProvider:           "qwen3-tts",
			QwenTTSModel:          "/models/qwen-a",
			QwenTTSBinary:         "/bin/qwen3-tts-cli",
			QwenTTSMode:           "customvoice",
			QwenTTSVoice:          "vivian",
			QwenTTSLanguage:       "English",
			QwenTTSInstruction:    "calm and precise",
			QwenTTSReferenceAudio: ref,
			QwenTTSReferenceText:  "reference transcript",
			QwenTTSConsent:        true,
		}
		tc.mutate(&mutated)
		if got := synthIdentityFor(&mutated); got == base {
			t.Errorf("changing Qwen %s must change identity", tc.name)
		}
	}

	if err := os.WriteFile(ref, []byte("reference-b"), 0o600); err != nil {
		t.Fatal(err)
	}
	refConfig := &config.Config{
		TTSProvider: "qwen3-tts", QwenTTSModel: "/models/qwen-a", QwenTTSBinary: "/bin/qwen3-tts-cli", QwenTTSReferenceAudio: ref,
	}
	beforeRef := synthIdentityFor(refConfig)
	changedRef := synthIdentityFor(refConfig)
	if changedRef != beforeRef {
		t.Fatal("unchanged reference audio content changed identity")
	}
	if err := os.WriteFile(ref, []byte("reference-c"), 0o600); err != nil {
		t.Fatal(err)
	}
	changedRef = synthIdentityFor(refConfig)
	if changedRef == beforeRef {
		t.Fatal("changing reference audio content must change identity")
	}
}

func TestPopulateTTSMetadataUsesHashesForQwenReferences(t *testing.T) {
	ref := filepath.Join(t.TempDir(), "voice.wav")
	if err := os.WriteFile(ref, []byte("private audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		TTSProvider: "qwen3-tts", QwenTTSModel: "/models/customvoice", QwenTTSBinary: "qwen3-tts-cli",
		QwenTTSMode: "approved_clone", QwenTTSVoice: "speaker-a", QwenTTSLanguage: "English",
		QwenTTSInstruction: "private instruction", QwenTTSReferenceAudio: ref, QwenTTSReferenceText: "private transcript",
	}
	var opts render.Options
	populateTTSMetadata(&opts, cfg)
	if opts.TTSProvider != "qwen3-tts" || opts.TTSMode != "approved_clone" || opts.TTSVoice != "speaker-a" {
		t.Fatalf("metadata = %+v, want resolved Qwen fields", opts)
	}
	if opts.TTSInstructionSHA256 == "private instruction" || opts.TTSReferenceTranscriptSHA256 == "private transcript" || opts.TTSReferenceAudioSHA256 == "private audio" {
		t.Fatalf("metadata leaked private reference content: %+v", opts)
	}
}

// TestApplyVoiceOverridesRecordsEffectiveValues guards manifest auditability:
// a config-driven render (no CLI flags) must still end up with the effective
// voice/speed in opts, which is what manifests and resume keys record.
func TestApplyVoiceOverridesRecordsEffectiveValues(t *testing.T) {
	cfg := &config.Config{TTSVoice: "af_heart", SpeechSpeed: 1.1}
	opts := render.Options{}
	applyVoiceOverrides(cfg, &opts)
	if opts.Voice != "af_heart" || opts.Speed != 1.1 {
		t.Fatalf("opts = %q/%v, want config-derived af_heart/1.1", opts.Voice, opts.Speed)
	}

	cfg = &config.Config{TTSVoice: "af_heart", SpeechSpeed: 1.1}
	opts = render.Options{Voice: "bm_fable", Speed: 0.9}
	applyVoiceOverrides(cfg, &opts)
	if cfg.TTSVoice != "bm_fable" || cfg.SpeechSpeed != 0.9 {
		t.Fatalf("cfg = %q/%v, want CLI overrides applied", cfg.TTSVoice, cfg.SpeechSpeed)
	}
	if opts.Voice != "bm_fable" || opts.Speed != 0.9 {
		t.Fatalf("opts = %q/%v, want CLI values", opts.Voice, opts.Speed)
	}

	cfg = &config.Config{TTSProvider: "qwen3-tts", QwenTTSVoice: "Vivian", QwenTTSLanguage: "Auto"}
	opts = render.Options{Voice: "Ryan", Language: "English"}
	applyVoiceOverrides(cfg, &opts)
	if cfg.QwenTTSVoice != "Ryan" || cfg.QwenTTSLanguage != "English" {
		t.Fatalf("Qwen cfg = voice %q language %q, want Ryan/English", cfg.QwenTTSVoice, cfg.QwenTTSLanguage)
	}
	if opts.Voice != "Ryan" || opts.Language != "English" {
		t.Fatalf("Qwen opts = voice %q language %q, want Ryan/English", opts.Voice, opts.Language)
	}
}

// Two audio8 voices used to produce the same synth identity, because the
// identity read tts_voice — a key audio8 never touches. A --resume across a
// voice change would then skip the completed segments and splice the two
// voices into one file.
func TestSynthIdentityDistinguishesAudio8Voices(t *testing.T) {
	packaged := synthIdentityFor(&config.Config{TTSProvider: "audio8", SpeechSpeed: 1})
	if !strings.Contains(packaged, "voice="+config.Audio8PackagedVoice) {
		t.Fatalf("identity = %q, want the packaged voice named even when the key is empty", packaged)
	}

	mine := synthIdentityFor(&config.Config{TTSProvider: "audio8", Audio8Voice: "mine", SpeechSpeed: 1})
	if mine == packaged {
		t.Fatal("changing audio8_voice must change the synth identity, or --resume splices two voices")
	}
	yours := synthIdentityFor(&config.Config{TTSProvider: "audio8", Audio8Voice: "yours", SpeechSpeed: 1})
	if yours == mine {
		t.Fatal("two different registered voices share a synth identity")
	}

	// A stale Kokoro voice must not leak into an audio8 identity: audio8 does
	// not read it, so it cannot be allowed to decide whether a resume matches.
	stale := synthIdentityFor(&config.Config{
		TTSProvider: "audio8", Audio8Voice: "mine", TTSVoice: "af_bella", SpeechSpeed: 1,
	})
	if stale != mine {
		t.Errorf("tts_voice changed an audio8 identity:\n %q\n %q", stale, mine)
	}
}

// render --voice under audio8 has to reach the key audio8 reads, and the
// manifest has to record the voice that actually spoke.
func TestApplyVoiceOverridesRoutesAudio8(t *testing.T) {
	tests := []struct {
		name       string
		cfg        config.Config
		flagVoice  string
		wantAudio8 string
		wantKokoro string
		wantOpts   string
	}{
		{
			name:       "--voice reaches audio8_voice, not tts_voice",
			cfg:        config.Config{TTSProvider: "audio8", TTSVoice: "af_heart"},
			flagVoice:  "mine",
			wantAudio8: "mine",
			wantKokoro: "af_heart",
			wantOpts:   "mine",
		},
		{
			name:       "no --voice keeps the configured audio8 voice",
			cfg:        config.Config{TTSProvider: "audio8", Audio8Voice: "mine"},
			wantAudio8: "mine",
			wantOpts:   "mine",
		},
		{
			name:       "kokoro is untouched",
			cfg:        config.Config{TTSProvider: "kokoro", TTSVoice: "af_heart"},
			flagVoice:  "af_bella",
			wantKokoro: "af_bella",
			wantOpts:   "af_bella",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.cfg
			opts := render.Options{Voice: tt.flagVoice}
			applyVoiceOverrides(&cfg, &opts)
			if cfg.Audio8Voice != tt.wantAudio8 {
				t.Errorf("Audio8Voice = %q, want %q", cfg.Audio8Voice, tt.wantAudio8)
			}
			if cfg.TTSVoice != tt.wantKokoro {
				t.Errorf("TTSVoice = %q, want %q", cfg.TTSVoice, tt.wantKokoro)
			}
			if opts.Voice != tt.wantOpts {
				t.Errorf("opts.Voice = %q, want %q (the manifest records this)", opts.Voice, tt.wantOpts)
			}
		})
	}
}

// populateTTSMetadata feeds the manifest; under audio8 it recorded the Kokoro
// key, so a manifest could not say which voice rendered the file.
func TestPopulateTTSMetadataRecordsTheAudio8Voice(t *testing.T) {
	var opts render.Options
	populateTTSMetadata(&opts, &config.Config{TTSProvider: "audio8", Audio8Voice: "mine", TTSVoice: "af_heart"})
	if opts.TTSVoice != "mine" {
		t.Errorf("manifest voice = %q, want mine", opts.TTSVoice)
	}

	opts = render.Options{}
	populateTTSMetadata(&opts, &config.Config{TTSProvider: "audio8", TTSVoice: "af_heart"})
	if opts.TTSVoice != config.Audio8PackagedVoice {
		t.Errorf("manifest voice = %q, want the packaged reference named explicitly", opts.TTSVoice)
	}
}

// TestNewRenderSynthVoiceForAnUntouchedAudio8Config is the reviewer's blocker:
// newRenderSynth seeded the synthesizer's voice from cfg.TTSVoice whatever the
// provider, so a config that only set tts_provider: audio8 carried Kokoro's
// af_heart default into a provider that now resolves what it is handed —
// "no such registered voice: af_heart" on the untouched-config path that main
// rendered fine.
//
// The synthesizer's field is unexported and the constructor loads real config
// and a real model, so this asserts the value that fills it.
func TestNewRenderSynthVoiceForAnUntouchedAudio8Config(t *testing.T) {
	tests := []struct {
		name string
		cfg  config.Config
		want string
	}{
		{
			name: "audio8 with nothing but the provider set",
			cfg:  config.Config{TTSProvider: "audio8", TTSVoice: "af_heart"},
			want: config.Audio8PackagedVoice,
		},
		{
			name: "audio8 with a registered voice",
			cfg:  config.Config{TTSProvider: "audio8", TTSVoice: "af_heart", Audio8Voice: "mine"},
			want: "mine",
		},
		{
			name: "kokoro is unchanged",
			cfg:  config.Config{TTSProvider: "kokoro", TTSVoice: "af_bella"},
			want: "af_bella",
		},
		{
			name: "an empty kokoro voice still passes empty, so the provider's own default applies",
			cfg:  config.Config{TTSProvider: "kokoro"},
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := config.TTSVoiceFor(&tt.cfg, tt.cfg.TTSProvider); got != tt.want {
				t.Errorf("synth voice = %q, want %q", got, tt.want)
			}
		})
	}
}

// The whole render chain has to agree on the voice: the synthesizer speaks it,
// the manifest records it, and the resume key is derived from it. Three sites
// meant three chances to disagree.
func TestRenderVoiceIsConsistentAcrossTheChain(t *testing.T) {
	for _, cfg := range []config.Config{
		{TTSProvider: "audio8", TTSVoice: "af_heart", SpeechSpeed: 1},
		{TTSProvider: "audio8", TTSVoice: "af_heart", Audio8Voice: "mine", SpeechSpeed: 1},
	} {
		var opts render.Options
		populateTTSMetadata(&opts, &cfg)
		synth := config.TTSVoiceFor(&cfg, cfg.TTSProvider)
		if opts.TTSVoice != synth {
			t.Errorf("manifest records %q but the synthesizer speaks %q", opts.TTSVoice, synth)
		}
		if id := synthIdentityFor(&cfg); !strings.Contains(id, "/voice="+synth) {
			t.Errorf("resume identity %q does not carry the voice %q", id, synth)
		}
	}
}

// The reported failure: the app was left on qwen3-tts, and a script asking for
// a Phonon voice at normal speed got "qwen3-tts does not support --speed".
// --tts-provider picks the engine for the one call.
func TestResolveRenderTTSConfigUsesTheNamedEngine(t *testing.T) {
	cfg := &config.Config{TTSProvider: "qwen3-tts", QwenTTSMode: "customvoice", QwenTTSVoice: "Vivian", QwenTTSLanguage: "Auto"}
	opts := render.Options{Provider: "OpenAI-Speech", Voice: "Miles", Speed: 1}
	if err := resolveRenderTTSConfig(cfg, &opts); err != nil {
		t.Fatalf("resolveRenderTTSConfig() error = %v", err)
	}
	if cfg.TTSProvider != config.OpenAISpeechProviderName {
		t.Errorf("engine = %q, want %q", cfg.TTSProvider, config.OpenAISpeechProviderName)
	}
	if got := config.TTSVoiceFor(cfg, cfg.TTSProvider); got != "Miles" {
		t.Errorf("synth voice = %q, want Miles", got)
	}
	if cfg.QwenTTSVoice != "Vivian" {
		t.Errorf("qwen voice changed to %q; a voice for another engine must not land on Qwen's key", cfg.QwenTTSVoice)
	}
	if opts.TTSProvider != config.OpenAISpeechProviderName || opts.TTSVoice != "Miles" || opts.Speed != 1 {
		t.Errorf("manifest metadata = provider %q voice %q speed %v", opts.TTSProvider, opts.TTSVoice, opts.Speed)
	}
	if id := synthIdentityFor(cfg); !strings.HasPrefix(id, config.OpenAISpeechProviderName) {
		t.Errorf("resume identity %q does not name the requested engine", id)
	}
}

func TestResolveRenderTTSConfigRejectsAnUnknownEngine(t *testing.T) {
	cfg := &config.Config{TTSProvider: "kokoro"}
	opts := render.Options{Provider: "phonon"}
	err := resolveRenderTTSConfig(cfg, &opts)
	if err == nil || !strings.Contains(err.Error(), "openai-speech") {
		t.Fatalf("error = %v, want one that lists the engines", err)
	}
	if cfg.TTSProvider != "kokoro" {
		t.Errorf("engine changed to %q on a refused override", cfg.TTSProvider)
	}
}

func TestResolveRenderTTSConfigQwenSpeed(t *testing.T) {
	for _, tt := range []struct {
		speed   float64
		wantErr bool
	}{
		{speed: 0},
		{speed: 1},
		{speed: 1.2, wantErr: true},
	} {
		cfg := &config.Config{TTSProvider: "qwen3-tts", QwenTTSMode: "customvoice", SpeechSpeed: 1.1}
		opts := render.Options{Speed: tt.speed}
		err := resolveRenderTTSConfig(cfg, &opts)
		if (err != nil) != tt.wantErr {
			t.Errorf("speed %v: error = %v, wantErr %v", tt.speed, err, tt.wantErr)
		}
		if err == nil && (cfg.SpeechSpeed != 0 || opts.Speed != 0) {
			t.Errorf("speed %v: qwen render carries speed cfg=%v opts=%v, want model-native", tt.speed, cfg.SpeechSpeed, opts.Speed)
		}
	}
}
