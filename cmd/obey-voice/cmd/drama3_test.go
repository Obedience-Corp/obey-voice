//go:build !integration

package cmd

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/render"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

func TestDrama3RenderUsesItsOwnVoiceKey(t *testing.T) {
	cfg := &config.Config{TTSProvider: "kokoro", TTSVoice: "af_heart", SpeechSpeed: 0.95, ModelsDir: t.TempDir()}
	opts := render.Options{Provider: "drama-3", Voice: "narrator", Seed: 4}
	if err := resolveRenderTTSConfig(cfg, &opts); err != nil {
		t.Fatal(err)
	}
	if cfg.TTSVoice != "af_heart" || cfg.Drama3Voice != "narrator" || opts.Speed != 0 || opts.TTSVoice != "narrator" {
		t.Errorf("cfg voice %q/%q, opts %+v", cfg.TTSVoice, cfg.Drama3Voice, opts)
	}
}

func TestDrama3RefusesWhatItCannotDo(t *testing.T) {
	for name, opts := range map[string]render.Options{
		"--speed": {Provider: "drama-3", Speed: 1.2},
		"--seed":  {Provider: "kokoro", Seed: 3},
	} {
		if err := resolveRenderTTSConfig(&config.Config{}, &opts); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
}

func TestDrama3VoiceCommandsAndResumeIdentity(t *testing.T) {
	models := t.TempDir()
	t.Setenv("MODELS_DIR", models)
	wav := filepath.Join(t.TempDir(), "me.wav")
	register := func(args ...string) error {
		_, err := runVoicesCmd(t, append([]string{"register", "narrator", "--provider", "drama-3", "--wav", wav}, args...)...)
		return err
	}
	write := func(seconds int) {
		if err := audio.WriteWAVFloat32(wav, 16000, make([]float32, seconds*16000)); err != nil {
			t.Fatal(err)
		}
	}
	write(2)
	if err := register("--text", "Hello."); err == nil || !strings.Contains(err.Error(), "--consent") {
		t.Fatalf("without consent: %v", err)
	}
	if err := register("--text", "Hello.", "--consent"); err != nil {
		t.Fatal(err)
	}
	out, err := runVoicesCmd(t, "registered", "--provider", "drama-3", "--json")
	if err != nil || !strings.Contains(out, `"narrator"`) {
		t.Fatalf("registered = %s, %v", out, err)
	}

	orig := voiceStack
	voiceStack.newProvider = func(*config.Config) (tts.Provider, func(), error) {
		t.Error("listing voices started the engine")
		return nil, nil, errors.New("not in this test")
	}
	for _, args := range [][]string{{"--provider", "drama-3"}, {"--provider", "drama-3", "--json"}} {
		if out, err := runVoicesCmd(t, args...); err != nil || !strings.Contains(out, "narrator") {
			t.Errorf("voices %v = %s, %v", args, out, err)
		}
	}
	voiceStack = orig

	cfg := &config.Config{TTSProvider: "drama-3", Drama3Voice: "narrator", ModelsDir: models}
	before := drama3Identity(cfg, 0)
	if before == drama3Identity(cfg, 1) {
		t.Error("another seed has the same resume identity")
	}
	write(3)
	if err := register("--text", "Hello.", "--consent", "--overwrite"); err != nil {
		t.Fatal(err)
	}
	if before == drama3Identity(cfg, 0) {
		t.Error("a re-registered voice has the same resume identity")
	}
	if _, err := runVoicesCmd(t, "remove", "narrator", "--provider", "drama-3"); err != nil {
		t.Fatal(err)
	}
	if _, err := runVoicesCmd(t, "remove", "narrator", "--provider", "drama-3"); err == nil {
		t.Error("removing a missing voice succeeded")
	}
}
