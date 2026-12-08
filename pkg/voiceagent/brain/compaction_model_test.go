package brain

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/ollama/ollama/api"
)

func TestCompactModelChosenForAConversationWinsOverTheSetting(t *testing.T) {
	o := &OllamaBrain{model: "big", cfg: &config.Config{CompactModel: "configured"}}
	req := &api.ChatRequest{Model: "big"}
	for chosen, want := range map[string]string{"": "configured", "picked": "picked", "big": "big"} {
		if got := o.compactionRequest(WithCompactModel(t.Context(), chosen), req).Model; got != want {
			t.Errorf("chosen %q: model = %q, want %q", chosen, got, want)
		}
	}
}

func TestCompactionFallsBackOnlyWhenThePromptIsTooLong(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		refusal string
		falls   bool
	}{
		{"mlx runner", 400, "input length (153064 tokens) exceeds the model's maximum context length (128000 tokens)", true},
		{"llama runner", 400, "request (12031 tokens) exceeds the available context size (8192 tokens), try increasing it", true},
		{"another bad request", 400, "invalid options", false},
		{"server error", 500, "context deadline exceeded", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var models []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req api.ChatRequest
				_ = json.NewDecoder(r.Body).Decode(&req)
				models = append(models, req.Model)
				if req.Model == "small" {
					if req.Truncate == nil || *req.Truncate {
						t.Error("compaction model may truncate the conversation")
					}
					w.WriteHeader(tt.status)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": tt.refusal})
					return
				}
				_, _ = io.WriteString(w, `{"message":{"role":"assistant","content":"summary"},"done":true}`+"\n")
			}))
			t.Cleanup(server.Close)
			base, _ := url.Parse(server.URL)
			o := &OllamaBrain{client: api.NewClient(base, http.DefaultClient), model: "big", cfg: &config.Config{CompactModel: "small"}}
			var notices []string
			o.SetInfoSink(func(i events.Info) { notices = append(notices, i.Message) })

			var summary string
			err := o.clientChat(withModelRequestPurpose(t.Context(), PurposeCompaction), &api.ChatRequest{Model: "big"},
				func(r api.ChatResponse) error { summary += r.Message.Content; return nil })

			if !tt.falls {
				if err == nil || !slices.Equal(models, []string{"small"}) || len(notices) != 0 {
					t.Fatalf("err=%v models=%v notices=%v", err, models, notices)
				}
				return
			}
			if err != nil || summary != "summary" || !slices.Equal(models, []string{"small", "big"}) {
				t.Fatalf("err=%v summary=%q models=%v", err, summary, models)
			}
			if len(notices) != 1 || !strings.Contains(notices[0], "too long for small") {
				t.Fatalf("notices = %v", notices)
			}
		})
	}
}
