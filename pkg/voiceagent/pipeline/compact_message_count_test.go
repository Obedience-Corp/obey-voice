package pipeline

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/ollama/ollama/api"
)

// One request answered after 55 tool calls is 112 stored messages and a small
// share of the context window. The message count alone starts a summary only
// when no token budget is watching the window.
func TestToolHeavyTurnCompactsOnTokensNotMessages(t *testing.T) {
	for _, tc := range []struct {
		name      string
		softLimit float64
		summaries int32
	}{{"token budget on", .8, 0}, {"token budget off", 0, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			var summaries atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/tags" {
					_, _ = fmt.Fprint(w, `{"models":[{"name":"m"}]}`)
					return
				}
				var req api.ChatRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				summaries.Add(1)
				_, _ = fmt.Fprintln(w, `{"message":{"role":"assistant","content":"The service is running."},"done":true,"done_reason":"stop"}`)
			}))
			defer srv.Close()
			cfg := &config.Config{OllamaHost: srv.URL, OllamaModel: "m", OllamaNumCtx: 32768, ContinuityNumCtxCeil: 32768, ContinuitySoftLimitRatio: tc.softLimit, ContinuityIntegrityEnabled: true, ContinuityArchiveEnabled: true, MaxHistory: 40, PromptsDir: t.TempDir(), WorkDir: t.TempDir()}
			b, err := brain.NewOllama(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := brain.CloseProvider(b); err != nil {
					t.Error(err)
				}
			}()
			hist := []brain.Turn{{Role: "user", Content: "get the service running"}}
			for r := range 55 {
				id := fmt.Sprintf("call-%02d", r)
				hist = append(hist,
					brain.Turn{Role: "assistant", ToolCalls: []brain.TurnToolCall{{ID: id, Name: "run_command", Arguments: "{}"}}},
					brain.Turn{Role: "tool", ToolName: "run_command", ToolCallID: id, Content: "ok"})
			}
			hist = append(hist, brain.Turn{Role: "assistant", Content: "It is running."})
			if err := b.ImportHistory(hist); err != nil {
				t.Fatal(err)
			}
			if got := len(b.ContextHistory()); got != len(hist) {
				t.Fatalf("fixture holds %d messages, want %d", got, len(hist))
			}
			if b.NeedsContinuityCompact("thanks") {
				t.Fatal("fixture reached token pressure")
			}
			var stages []string
			bus := events.NewBus()
			events.Subscribe(bus, func(e events.CompactionProgress) { stages = append(stages, e.Stage) })
			p := &Pipeline{Brain: b, CompactPrompt: "Summarize.", AutoCompactAfter: cfg.MaxHistory * 2, Events: bus}
			var logged bytes.Buffer
			log.SetOutput(&logged)
			err = p.prepareTurn(t.Context(), "thanks", nil, nil)
			log.SetOutput(os.Stderr)
			if err != nil {
				t.Fatal(err)
			}
			if want := "compact.start reason=messages messages=112 message_mark=80"; (tc.summaries > 0) != strings.Contains(logged.String(), want) {
				t.Fatalf("log %q, want %q only when a summary starts", logged.String(), want)
			}
			if summaries.Load() != tc.summaries {
				t.Fatalf("%d summary requests for %d messages, want %d (stages %v)", summaries.Load(), len(hist), tc.summaries, stages)
			}
		})
	}
}
