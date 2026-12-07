package brain

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/ollama/ollama/api"
)

// A model on the MLX runner holds its whole advertised window whatever a
// request asks for, so the conversation uses all of it. Other runners set
// aside memory for the window a model loads with: the configured window
// stands, lowered to the model's maximum. Only an MLX model is shown, since
// the listing already carries a llama.cpp model's window.
func TestConversationWindowFitsTheModel(t *testing.T) {
	for name, c := range map[string]struct {
		listed           listedModel
		showStatus       int
		configured, want int
		wantShows        int
	}{
		"mlx keeps the setting":        {mlxListed(), http.StatusOK, 131072, 131072, 1},
		"mlx model maximum":            {mlxListed(), http.StatusOK, 0, 1048576, 1},
		"mlx unreadable keeps setting": {mlxListed(), http.StatusInternalServerError, 32768, 32768, 1},
		"mlx unreadable maximum":       {mlxListed(), http.StatusInternalServerError, 0, 32768, 1},
		"llama.cpp fits":               {llamaListed(262144), http.StatusOK, 131072, 131072, 0},
		"llama.cpp too large":          {llamaListed(8192), http.StatusOK, 32768, 8192, 0},
		"llama.cpp unknown":            {llamaListed(0), http.StatusOK, 65536, 65536, 0},
		"llama.cpp model maximum":      {llamaListed(262144), http.StatusOK, 0, 262144, 0},
	} {
		t.Run(name, func(t *testing.T) {
			shows := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				shows++
				if c.showStatus != http.StatusOK {
					w.WriteHeader(c.showStatus)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"model_info": map[string]any{"general.architecture": "fixture", "fixture.context_length": 1048576}})
			}))
			defer server.Close()
			base, _ := url.Parse(server.URL)
			cfg := &config.Config{OllamaModel: "any-model", OllamaNumCtx: c.configured, ContinuityNumCtxCeil: c.configured}
			got := conversationWindow(t.Context(), api.NewClient(base, server.Client()), c.listed, cfg)
			if got.OllamaNumCtx != c.want || got.ContinuityNumCtxCeil != c.want || shows != c.wantShows {
				t.Fatalf("window = %d/%d after %d shows", got.OllamaNumCtx, got.ContinuityNumCtxCeil, shows)
			}
			if cfg.OllamaNumCtx != c.configured {
				t.Fatal("the shared config was changed")
			}
		})
	}
}

func mlxListed() listedModel {
	var m listedModel
	m.Details.Runner = "mlx"
	return m
}

func llamaListed(window int) listedModel {
	var m listedModel
	m.Details.Runner, m.Details.ContextLength = "llamacpp", window
	return m
}

// The constructor reads the runner from the same /api/tags reply it checks the
// model in, and asks for the maximum only for an MLX model. The configured
// window stands on both runners when it fits.
func TestConstructorReadsTheWindowFromTheListing(t *testing.T) {
	for _, runner := range []string{"mlx", "llamacpp"} {
		t.Run(runner, func(t *testing.T) {
			shows := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/tags":
					fmt.Fprintf(w, `{"models":[{"name":"chat-model","details":{"runner":%q,"context_length":65536}}]}`, runner)
				case "/api/show":
					shows++
					fmt.Fprint(w, `{"model_info":{"general.architecture":"fixture","fixture.context_length":1048576}}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			cfg := ollamaConstructorConfig(t, server.URL)
			cfg.SkillsEnabled, cfg.OllamaEmbeddingModel = false, ""
			cfg.OllamaNumCtx, cfg.ContinuityNumCtxCeil = 131072, 131072
			o, err := newOllamaHTTP(t.Context(), cfg, server.Client(), server.Client())
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]int{"mlx": 131072, "llamacpp": 65536}[runner]
			if o.cfg.OllamaNumCtx != want || shows != map[string]int{"mlx": 1, "llamacpp": 0}[runner] {
				t.Fatalf("window = %d after %d shows", o.cfg.OllamaNumCtx, shows)
			}
		})
	}
}

// A window larger than the default keeps every turn while tokens fit; the
// default window keeps the turn marks.
func TestLargeWindowKeepsTurnsWhileTheyFit(t *testing.T) {
	for _, window := range []int{32768, 131072} {
		cfg := continuityConfig()
		cfg.OllamaNumCtx, cfg.ContinuityNumCtxCeil = window, window
		o := &OllamaBrain{cfg: cfg}
		for i := range 30 {
			o.appendMessage(api.Message{Role: "user", Content: fmt.Sprintf("Line %d.", i)}, nil)
			o.appendMessage(api.Message{Role: "assistant", Content: fmt.Sprintf("Reply %d.", i)}, nil)
			o.trimHistory()
		}
		if kept := userTurns(o.history); (kept == 30) != (window > turnMarkWindow) {
			t.Fatalf("window %d kept %d of 30 turns", window, kept)
		}
	}
}
