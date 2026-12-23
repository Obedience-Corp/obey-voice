//go:build !integration

package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/prompts"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/session"
)

// newInstall is an empty install whose Ollama has the named models. A name
// ending in -embed cannot chat, and one ending in -cloud is hosted.
func newInstall(t *testing.T, settings string, models ...string) {
	t.Helper()
	config.SetConfigDirForTest(t, t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/tags":
			list := []map[string]any{}
			for _, name := range models {
				m := map[string]any{"name": name, "model": name, "size": 1}
				if strings.HasSuffix(name, "-cloud") {
					m["remote_host"] = "https://example.com"
				}
				list = append(list, m)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"models": list})
		case "/api/show":
			var req struct{ Model string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			can := `["completion","tools"]`
			if strings.HasSuffix(req.Model, "-embed") {
				can = `["embedding"]`
			}
			fmt.Fprintf(w, `{"capabilities":%s}`, can)
		default:
			fmt.Fprintln(w, `{"message":{"role":"assistant","content":"ready"},"done":true}`)
		}
	}))
	t.Cleanup(srv.Close)
	data := fmt.Sprintf("ollama_host: %s\nvad_enabled: false\n%s", srv.URL, settings)
	if err := os.WriteFile(filepath.Join(config.ConfigDir(), "config.yaml"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := prompts.Seed(config.PromptsDir()); err != nil {
		t.Fatal(err)
	}
	writeAckTestPersona(t, "obey", "You are Obey.")
}

func TestAStartPicksTheOnlySuitableModel(t *testing.T) {
	newInstall(t, "", "words-embed", "far-cloud", "local")
	rt, err := conversationRuntimeBuilderFor(nil, true, true)(t.Context(), nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Cleanup()
	saved, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if rt.ChoseModel != "local" || rt.SessionCfg.OllamaModel != "local" || saved.OllamaModel != "local" {
		t.Fatalf("chose %q, answers with %q, saved %q", rt.ChoseModel, rt.SessionCfg.OllamaModel, saved.OllamaModel)
	}
}

func TestAStartThatCannotAnswerSaysWhatIsMissing(t *testing.T) {
	for _, tc := range []struct {
		name, settings string
		models         []string
		reason         brain.NotReadyReason
		offers         int
	}{
		{"several models", "", []string{"one", "two"}, brain.NoModel, 2},
		{"only a hosted model", "", []string{"far-cloud"}, brain.NoModel, 1},
		{"only an embedding model", "", []string{"words-embed"}, brain.NoModel, 0},
		{"no models", "", nil, brain.NoModel, 0},
		{"model not installed", "ollama_model: gone\n", []string{"one"}, brain.ModelMissing, 1},
		{"program not installed", "brain_provider: claude\n", nil, brain.ProgramMissing, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newInstall(t, tc.settings, tc.models...)
			if tc.reason == brain.ProgramMissing {
				t.Setenv("PATH", t.TempDir())
			}
			// Voice on: with nothing able to answer, no speech model may be
			// downloaded.
			var stages []string
			_, err := conversationRuntimeBuilderFor(nil, false, false)(t.Context(),
				func(s appTUI.BuildStage) { stages = append(stages, s.Label) }, "", "")
			failed, ok := errors.AsType[*appTUI.BuildError](err)
			if !ok {
				t.Fatalf("error = %v", err)
			}
			problem, ok := errors.AsType[*brain.NotReadyError](err)
			if !ok || problem.Reason != tc.reason || len(failed.Models) != tc.offers || failed.PersonaID != "obey" {
				t.Fatalf("failed = %+v, problem = %+v", failed, problem)
			}
			if got := strings.Join(stages, ","); strings.Contains(got, "Checking models") || strings.Contains(got, "Downloading") {
				t.Fatalf("went on to the speech models: %s", got)
			}
			if saved, err := config.Load(); err != nil || saved.OllamaModel == "one" {
				t.Fatalf("chose for the user: %q, %v", saved.OllamaModel, err)
			}
		})
	}
}

func TestAFailedResumeNamesItsConversation(t *testing.T) {
	newInstall(t, "ollama_model: gone\n", "one")
	saved := session.New("ollama", "gone")
	if err := saved.Save([]brain.Turn{{Role: "user", Content: "hello"}}); err != nil {
		t.Fatal(err)
	}
	_, err := conversationRuntimeBuilderFor(saved, true, true)(t.Context(), nil, "", "")
	if failed, ok := errors.AsType[*appTUI.BuildError](err); !ok || failed.SessionID != saved.ID {
		t.Fatalf("error = %#v", err)
	}
}

func TestSettingAModelOllamaLacksWarns(t *testing.T) {
	newInstall(t, "ollama_model: gone\n", "one")
	var out strings.Builder
	warnMissingModel(t.Context(), &out)
	if !strings.Contains(out.String(), "ollama pull gone") {
		t.Fatalf("no warning: %q", out.String())
	}
	if err := config.SetAndSave("ollama_model", "one"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if warnMissingModel(t.Context(), &out); out.Len() > 0 {
		t.Fatalf("warned about an installed model: %q", out.String())
	}
}

// Claude answers, but the persona's voice needs an Ollama that is not there.
func TestAStartWithoutItsVoiceSaysSo(t *testing.T) {
	newInstall(t, "brain_provider: claude\nopenai_speech_runtime: external\nopenai_speech_url: http://127.0.0.1:1/v1\n")
	if _, err := persona.UpdateStack("obey", persona.Brain{}, persona.TTS{Provider: config.OpenAISpeechProviderName, Voice: "Harper"}); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	_, err := conversationRuntimeBuilderFor(nil, true, false)(t.Context(), nil, "", "")
	if _, ok := errors.AsType[*config.SpeechNotReadyError](err); !ok {
		t.Fatalf("error = %v", err)
	}
	if failed, ok := errors.AsType[*appTUI.BuildError](err); !ok || failed.PersonaID != "obey" {
		t.Fatalf("error = %#v", err)
	}
}
