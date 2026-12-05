package brain

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ollama/ollama/api"
)

const loopedThought = "Actually, I think the best approach is to respond to the user's question. But I need to get the weather information first. Let me think about what's the best response.\n\nHmm, but I only have the \"route\" tool available. Let me think about how to handle this.\n\n"

func TestThinkingLoopSpotsRepeatedReasoning(t *testing.T) {
	var l thinkingLoop
	looped := false
	for range 4 {
		// Chunks split mid-sentence, as a stream does.
		for chunk := range strings.SplitSeq(loopedThought, " ") {
			looped = looped || l.add(chunk+" ")
		}
	}
	if !looped {
		t.Fatal("four repeats of the same reasoning were not spotted")
	}
	var fresh thinkingLoop
	for _, s := range []string{"First I check the forecast for the city they named.", "Then I compare it with yesterday's temperature reading.", "Finally I answer in one short sentence for the listener."} {
		if fresh.add(s + " ") {
			t.Fatal("reasoning that moves on was taken for a loop")
		}
	}
}

// A streamed turn whose reasoning loops stops at the loop and is not continued.
func TestLoopingReasoningEndsTheTurn(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		enc := json.NewEncoder(w)
		for range 50 {
			if enc.Encode(api.ChatResponse{Message: api.Message{Role: "assistant", Thinking: loopedThought}}) != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
		_ = enc.Encode(api.ChatResponse{Done: true, DoneReason: "length"})
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	o := &OllamaBrain{cfg: continuityConfig(), client: api.NewClient(base, http.DefaultClient), model: "m"}
	stream, err := o.ThinkStream(t.Context(), "What's the weather?", StreamOptions{ToolsEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	drainStream(t, stream)
	result := <-stream.Done
	if !errors.Is(result.Err, ErrThinkingLoop) || requests.Load() != 1 {
		t.Fatalf("err=%v requests=%d", result.Err, requests.Load())
	}
}
