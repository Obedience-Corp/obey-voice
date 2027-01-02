//go:build !integration

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ollama/ollama/api"
	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/internal/scene"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts/drama3"
)

const sceneGenerateFixture = "../../../testdata/scenes/two-voices.generate.yaml"

// sceneAppConfig is a stand-in install: none of these tests may read the
// operator's real config or personas.
func sceneAppConfig() *config.Config {
	return &config.Config{TTSProvider: "kokoro", TTSVoice: "af_heart", BrainProvider: "ollama"}
}

// sceneProfiles builds an in-memory persona store from id -> provider/voice/tier.
func sceneProfiles(specs map[string][3]string) scene.PersonaLoader {
	return func(id string) (*persona.Profile, error) {
		spec, ok := specs[id]
		if !ok {
			return nil, os.ErrNotExist
		}
		return &persona.Profile{
			Schema:      persona.Schema,
			ID:          id,
			DisplayName: id,
			TTS:         persona.TTS{Provider: spec[0], Voice: spec[1], Tier: spec[2]},
		}, nil
	}
}

// scriptedBrain is a stand-in persona brain for the command tests: it answers
// with numbered lines, or fails on the call it is told to.
type scriptedBrain struct {
	name   string
	calls  int
	failAt int
}

func (b *scriptedBrain) ThinkFull(_ context.Context, _ string, opts brain.StreamOptions) (string, error) {
	b.calls++
	if opts.ToolsEnabled {
		return "", errors.New("tools were enabled on a scene brain")
	}
	if b.failAt != 0 && b.calls >= b.failAt {
		return "", errors.New("ollama: connection refused")
	}
	return fmt.Sprintf("%s line %d", b.name, b.calls), nil
}

func (b *scriptedBrain) ClearHistory()              {}
func (b *scriptedBrain) LoadHistory(_ []brain.Turn) {}

// sceneBrains is a brain factory that counts constructions and can make one
// persona's brain fail.
type sceneBrains struct {
	made   int
	failAt map[string]int
}

func (f *sceneBrains) factory(cfg *config.Config) (scene.Brain, error) {
	f.made++
	return &scriptedBrain{name: cfg.AgentName, failAt: f.failAt[cfg.AgentName]}, nil
}

// runSceneReal drives the real runner up to the point where it would construct
// TTS. Every test here asserts on something that happens before that, so no
// model is ever loaded.
func runSceneReal(t *testing.T, load scene.PersonaLoader, args ...string) (string, string, error) {
	t.Helper()
	return runSceneRealWith(t, load, &sceneBrains{}, args...)
}

func runSceneRealWith(t *testing.T, load scene.PersonaLoader, brains *sceneBrains, args ...string) (string, string, error) {
	t.Helper()
	cmd := newSceneCmd(func(cmd *cobra.Command, opts scene.Options) error {
		return runSceneWith(cmd, opts, nil, load, func() (*config.Config, error) { return sceneAppConfig(), nil }, brains.factory)
	})
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

func distinctSceneProfiles() scene.PersonaLoader {
	return sceneProfiles(map[string][3]string{
		"samantha": {"kokoro", "af_heart", ""},
		"uncle-fu": {"kokoro", "am_michael", ""},
	})
}

func sceneJSON(t *testing.T, out string) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("summary is not JSON: %v\n%s", err, out)
	}
	return payload
}

// The encoder is resolved before a config is loaded, a persona is read, or a
// model is touched: a missing ffmpeg must not cost a Qwen worker start.
func TestSceneCmdEncoderPreflightRunsFirst(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "scene")
	cmd := newSceneCmd(runSceneText)
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{sceneFixture, "--out-dir", outDir, "--audio-format", "mp3", "--encoder", "obey-voice-no-such-encoder"})

	if err := cmd.Execute(); err == nil {
		t.Fatal("an unavailable encoder was accepted")
	}
	if _, err := os.Stat(outDir); !os.IsNotExist(err) {
		t.Errorf("the failed preflight created %s", outDir)
	}
}

// The effective mouths are what --require-distinct-voices judges. This is the
// pairing the declared persona fields cannot see: one persona names the app
// voice, the other inherits it.
func TestSceneCmdRequireDistinctVoicesUsesEffectiveMouths(t *testing.T) {
	inherited := sceneProfiles(map[string][3]string{
		"samantha": {"kokoro", "af_heart", ""},
		"uncle-fu": {"", "", ""},
	})

	_, errOut, err := runSceneReal(t, inherited, sceneFixture, "--out-dir", filepath.Join(t.TempDir(), "scene"), "--require-distinct-voices")
	if err == nil {
		t.Fatal("--require-distinct-voices accepted two personas that resolve to one voice")
	}
	if !contains(err.Error(), "sam and uncle") {
		t.Errorf("error does not name the colliding speakers: %v", err)
	}
	if contains(errOut, "warning") {
		t.Errorf("the refusal also warned:\n%s", errOut)
	}
}

// Without the flag the same collision warns and keeps going: one persona
// reading both parts is unusual, not forbidden.
func TestSceneCmdInheritedVoiceCollisionWarns(t *testing.T) {
	inherited := sceneProfiles(map[string][3]string{
		"samantha": {"kokoro", "af_heart", ""},
		"uncle-fu": {"", "", ""},
	})
	warnings := 0
	cmd := newSceneCmd(func(cmd *cobra.Command, opts scene.Options) error {
		doc, err := scene.Load(cmd.Context(), opts.Script)
		if err != nil {
			return err
		}
		plan, err := scene.BuildPlan(cmd.Context(), doc, opts, inherited)
		if err != nil {
			return err
		}
		cast, err := scene.BuildCast(sceneAppConfig(), plan.Cast)
		if err != nil {
			return err
		}
		warnings = len(scene.SharedVoices(cast))
		return reportSceneVoices(cmd, opts, cast)
	})
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{sceneFixture, "--out-dir", filepath.Join(t.TempDir(), "scene")})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("a shared voice must warn, not fail: %v", err)
	}
	if warnings != 1 {
		t.Fatalf("SharedVoices found %d collision(s), want 1", warnings)
	}
	if stderr := errOut.String(); !contains(stderr, "warning") || !contains(stderr, "sam and uncle") {
		t.Errorf("stderr does not warn about the shared voice:\n%s", stderr)
	}
}

// Two Qwen tiers would mean two resident multi-gigabyte workers. It is refused
// before anything constructs one.
func TestSceneCmdRejectsMixedQwenTiers(t *testing.T) {
	mixed := sceneProfiles(map[string][3]string{
		"samantha": {"qwen3-tts", "Vivian", "0.6b"},
		"uncle-fu": {"qwen3-tts", "Uncle_Fu", "1.7b"},
	})
	_, _, err := runSceneReal(t, mixed, sceneFixture, "--out-dir", filepath.Join(t.TempDir(), "scene"))
	if err == nil {
		t.Fatal("a mixed-tier cast was accepted")
	}
	if !contains(err.Error(), "one qwen tier") {
		t.Errorf("error does not explain the tier rule: %v", err)
	}
}

// saveSceneVoice stores a voice the way `voices register` would.
func saveSceneVoice(t *testing.T, models, name, transcript string) {
	t.Helper()
	if _, err := drama3.SaveVoice(models, drama3.Voice{Name: name, Transcript: transcript}, make([]float32, 2*24000), 24000, true); err != nil {
		t.Fatal(err)
	}
}

func drama3SceneCast(t *testing.T, models string, voices ...string) []scene.CastRuntime {
	t.Helper()
	cfg := sceneAppConfig()
	cfg.ModelsDir = models
	var members []scene.ResolvedCast
	for i, voice := range voices {
		id := fmt.Sprintf("host-%d", i)
		members = append(members, scene.ResolvedCast{ID: id, PersonaID: id, DisplayName: id, Profile: &persona.Profile{
			Schema: persona.Schema, ID: id, DisplayName: id, TTS: persona.TTS{Provider: "drama-3", Voice: voice},
		}})
	}
	cast, err := scene.BuildCast(cfg, members)
	if err != nil {
		t.Fatal(err)
	}
	if err := scene.ValidatePool(cast); err != nil {
		t.Fatal(err)
	}
	return cast
}

// The recording behind a name is part of a line's identity, so registering a
// voice again is noticed.
func TestSceneDrama3CastKnowsItsRecordings(t *testing.T) {
	models := t.TempDir()
	saveSceneVoice(t, models, "ana", "Hello.")
	saveSceneVoice(t, models, "ben", "Hi there.")
	revisions := func() []string {
		cast := drama3SceneCast(t, models, "ana", "ben")
		if err := prepareDrama3Cast(scene.Options{Seed: 2}, cast); err != nil {
			t.Fatal(err)
		}
		return []string{cast[0].Template.VoiceRevision, cast[1].Template.VoiceRevision}
	}
	before := revisions()
	if before[0] == "" || before[0] == before[1] {
		t.Fatalf("revisions = %q, want one per recording", before)
	}
	saveSceneVoice(t, models, "ana", "Hello again.")
	after := revisions()
	if after[0] == before[0] || after[1] != before[1] {
		t.Errorf("after registering ana again: %q -> %q", before, after)
	}
}

// What a Drama 3 cast lacks is reported before a line is written or a model is
// loaded, unless the run records nothing.
func TestSceneDrama3CastIsCheckedFirst(t *testing.T) {
	models := t.TempDir()
	saveSceneVoice(t, models, "ana", "Hello.")
	for name, tt := range map[string]struct {
		voices []string
		opts   scene.Options
		want   string
	}{
		"no voice":               {[]string{"ana", ""}, scene.Options{}, `"host-1" has no Drama 3 voice`},
		"voice not registered":   {[]string{"ana", "ben"}, scene.Options{}, `cast "host-1"`},
		"nothing will be spoken": {[]string{"ana", "ben"}, scene.Options{ResolveOnly: true}, ""},
		"everything is in place": {[]string{"ana", "ana"}, scene.Options{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			err := prepareDrama3Cast(tt.opts, drama3SceneCast(t, models, tt.voices...))
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !contains(err.Error(), tt.want)) {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestSceneCmdSeedNeedsDrama3(t *testing.T) {
	_, _, err := runSceneReal(t, distinctSceneProfiles(), sceneFixture, "--out-dir", filepath.Join(t.TempDir(), "scene"), "--seed", "2")
	if err == nil || !contains(err.Error(), "only by drama-3") {
		t.Fatalf("error = %v, want --seed refused for this cast", err)
	}
}

// A line that is only an emoji is silence for every engine, including the one
// that refuses to speak nothing.
func TestSceneDrama3SilentLine(t *testing.T) {
	samples, _, err := synthesizeSceneTurn(t.Context(), nil, scene.SynthTemplate{Provider: "drama-3", Voice: "ana"}, "\U0001F600")
	if err != nil || len(samples) != 0 {
		t.Errorf("got %d samples, err %v", len(samples), err)
	}
}

// --resolve-only generates the lines with both brains and writes the resolved
// script, and constructs no TTS: the run returns before the pool, so no turns/
// directory and no manifest appear.
func TestSceneCmdResolveOnlyGeneratesWithoutTTS(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "scene")
	brains := &sceneBrains{}

	out, _, err := runSceneRealWith(t, distinctSceneProfiles(), brains, sceneGenerateFixture, "--out-dir", outDir, "--resolve-only", "--json")
	if err != nil {
		t.Fatalf("resolve-only run failed: %v", err)
	}
	if brains.made != 2 {
		t.Errorf("constructed %d brains, want 2", brains.made)
	}
	payload := sceneJSON(t, out)
	for key, want := range map[string]any{"turns": 8.0, "completed": 8.0, "failed": 0.0, "conversation": "", "manifest": ""} {
		if payload[key] != want {
			t.Errorf("%s = %v, want %v", key, payload[key], want)
		}
	}
	if payload["script_resolved"] != filepath.Join(outDir, scene.ResolvedScriptFile) {
		t.Errorf("script_resolved = %v", payload["script_resolved"])
	}
	doc, err := scene.Load(t.Context(), filepath.Join(outDir, scene.ResolvedScriptFile))
	if err != nil {
		t.Fatalf("the resolved script does not load: %v", err)
	}
	if doc.Mode != scene.ModeVerbatim || len(doc.Turns) != 8 || doc.Turns[0].Text != "You're late." {
		t.Errorf("resolved script = %s with %d turns, first %q", doc.Mode, len(doc.Turns), doc.Turns[0].Text)
	}
	for _, name := range []string{scene.TurnsDir, scene.ManifestFile, scene.ConversationFile} {
		if _, statErr := os.Stat(filepath.Join(outDir, name)); !os.IsNotExist(statErr) {
			t.Errorf("a resolve-only run wrote %s", name)
		}
	}
}

// The personas' real Ollama brains still have the briefing and every earlier
// line in front of them at the end of the longest scene there can be. Only the
// server is a fake.
func TestSceneOllamaRemembersTheWholeScene(t *testing.T) {
	calls, last := 0, []api.Message(nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			_, _ = w.Write([]byte(`{"models":[{"name":"test:latest","model":"test:latest"}]}`))
			return
		}
		var req api.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		calls, last = calls+1, req.Messages
		_ = json.NewEncoder(w).Encode(api.ChatResponse{Done: true, DoneReason: "stop", Message: api.Message{
			Role: "assistant", Content: fmt.Sprintf("This is line number %d, and it is about as long as people talk.", calls),
		}})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OLLAMA_HOST", srv.URL)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.BrainProvider, cfg.OllamaHost, cfg.OllamaModel = "ollama", srv.URL, "test:latest"

	cmd := newSceneCmd(func(cmd *cobra.Command, opts scene.Options) error {
		return runSceneWith(cmd, opts, nil, distinctSceneProfiles(), func() (*config.Config, error) { return cfg, nil }, newSceneBrain)
	})
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{sceneGenerateFixture, "--out-dir", filepath.Join(t.TempDir(), "scene"), "--resolve-only", "--max-turns", strconv.Itoa(scene.MaxTurns)})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	if calls != scene.MaxTurns-1 {
		t.Fatalf("the brains wrote %d lines, want %d after the opener", calls, scene.MaxTurns-1)
	}
	var heard strings.Builder
	for _, m := range last {
		heard.WriteString(m.Content + "\n")
	}
	for _, want := range []string{"Uncle dodges why he is late.", "You're late.", "line number 1,", "line number 2,", "line number 100,"} {
		if !strings.Contains(heard.String(), want) {
			t.Errorf("the last speaker no longer has %q among its %d messages", want, len(last))
		}
	}
}

// A brain that fails mid-scene stops the run before any mouth is constructed:
// the prefix is on disk, the --json counts say so, and the exit is non-zero.
func TestSceneCmdGenerateBrainErrorSkipsTTS(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "scene")
	brains := &sceneBrains{failAt: map[string]int{"uncle-fu": 2}}

	out, _, err := runSceneRealWith(t, distinctSceneProfiles(), brains, sceneGenerateFixture, "--out-dir", outDir, "--json")
	if err == nil || !contains(err.Error(), "turn 4 (uncle)") {
		t.Fatalf("error = %v, want the failed turn named", err)
	}
	payload := sceneJSON(t, out)
	for key, want := range map[string]any{"turns": 3.0, "failed": 1.0, "conversation": ""} {
		if payload[key] != want {
			t.Errorf("%s = %v, want %v", key, payload[key], want)
		}
	}
	if _, statErr := os.Stat(filepath.Join(outDir, scene.ResolvedScriptFile)); statErr != nil {
		t.Errorf("the prefix was not persisted: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(outDir, scene.TurnsDir)); !os.IsNotExist(statErr) {
		t.Error("a failed generate run reached TTS")
	}
}

// A verbatim script with --resolve-only writes the scripts, constructs no
// brain and no mouth, and reports its written lines.
func TestSceneCmdVerbatimResolveOnlyWritesScriptsOnly(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "scene")
	brains := &sceneBrains{}

	out, _, err := runSceneRealWith(t, distinctSceneProfiles(), brains, sceneFixture, "--out-dir", outDir, "--resolve-only")
	if err != nil {
		t.Fatalf("resolve-only run failed: %v", err)
	}
	if brains.made != 0 {
		t.Errorf("a verbatim resolve constructed %d brain(s)", brains.made)
	}
	if !contains(out, "Resolved 4 turn(s) (0 generated)") {
		t.Errorf("summary:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(outDir, scene.ResolvedScriptFile)); statErr != nil {
		t.Errorf("no resolved script: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(outDir, scene.TurnsDir)); !os.IsNotExist(statErr) {
		t.Error("a resolve-only run reached TTS")
	}
}

// --mode generate on a script with no brief is refused at plan time, before
// the out-dir exists or a brain is constructed.
func TestSceneCmdGenerateNeedsABrief(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "scene")
	brains := &sceneBrains{}

	_, _, err := runSceneRealWith(t, distinctSceneProfiles(), brains, sceneFixture, "--out-dir", outDir, "--mode", "generate")
	if err == nil || !contains(err.Error(), "beats or an opener") {
		t.Fatalf("error = %v, want the missing-brief refusal", err)
	}
	if brains.made != 0 {
		t.Errorf("constructed %d brain(s) for a refused script", brains.made)
	}
	if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
		t.Errorf("the refused run created %s", outDir)
	}
}

// The --json summary is the contract a calling script reads: the counts come
// out even when a turn failed, and the exit is still non-zero.
func TestSceneFinishSceneJSON(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "scene")
	result := scene.Result{
		Conversation: filepath.Join(outDir, scene.ConversationFile),
		Manifest: scene.RunManifest{
			Schema:     scene.RunSchema,
			SampleRate: 24000,
			DurationMS: 4210,
			Turns: []scene.RunTurn{
				{Status: scene.StatusComplete},
				{Status: scene.StatusSkipped},
				{Status: scene.StatusFailed},
			},
		},
	}

	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	renderErr := os.ErrInvalid
	if err := finishScene(cmd, scene.Options{OutDir: outDir, JSON: true}, result, nil, renderErr); err != renderErr {
		t.Fatalf("finishScene returned %v, wanted the render error preserved for the exit code", err)
	}

	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("summary is not JSON: %v\n%s", err, out.String())
	}
	for key, want := range map[string]any{
		"turns": 3.0, "completed": 1.0, "skipped": 1.0, "failed": 1.0,
		"sample_rate": 24000.0, "duration_ms": 4210.0,
	} {
		if payload[key] != want {
			t.Errorf("%s = %v, want %v", key, payload[key], want)
		}
	}
	if payload["encoded"] == nil {
		t.Error("encoded is null, want an empty list")
	}
	for _, key := range []string{"output_dir", "conversation", "manifest", "script_resolved"} {
		if payload[key] == "" || payload[key] == nil {
			t.Errorf("%s is missing from the summary", key)
		}
	}
	// The manifest is persisted before the summary, so a failed run stays
	// resumable.
	if _, err := os.Stat(scene.ManifestPath(outDir)); err != nil {
		t.Errorf("no manifest was written: %v", err)
	}
}

// A provider that accepts a typed request but ignores the voice in it would
// read both parts identically while --require-distinct-voices still passed:
// the two personas declare different voices, so the mouths compare as distinct
// and only the pool rule can catch it. The cast is refused before any model
// loads.
func TestSceneCmdRejectsOneWorkerForBothVoices(t *testing.T) {
	single := sceneProfiles(map[string][3]string{
		"samantha": {"audio8", "voice-a", ""},
		"uncle-fu": {"audio8", "voice-b", ""},
	})
	outDir := filepath.Join(t.TempDir(), "scene")

	_, _, err := runSceneReal(t, single, sceneFixture, "--out-dir", outDir, "--require-distinct-voices")
	if err == nil {
		t.Fatal("a cast sharing one single-voice worker was accepted")
	}
	if !contains(err.Error(), "per-turn voice") {
		t.Errorf("error does not explain the refusal: %v", err)
	}
	if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
		t.Errorf("the refused run created %s", outDir)
	}
}
