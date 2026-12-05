package brain

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/ollama/ollama/api"
)

// A reply that uses the whole output allowance, as a thinking model does when
// it reasons at length, is continued with a fresh allowance instead of ending
// the turn. A model that never stops still ends after the continuation
// attempts, each held to one allowance.
func TestReplyThatUsesTheWholeAllowanceIsContinued(t *testing.T) {
	for name, stops := range map[string]bool{"long thought": true, "runaway": false} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var caps []any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req api.ChatRequest
				_ = json.NewDecoder(r.Body).Decode(&req)
				mu.Lock()
				caps = append(caps, req.Options["num_predict"])
				n := len(caps)
				mu.Unlock()
				if n == 1 || !stops {
					fmt.Fprintln(w, `{"message":{"role":"assistant","thinking":"still thinking"},"done":true,"done_reason":"length","prompt_eval_count":500,"eval_count":200}`)
					return
				}
				fmt.Fprintln(w, `{"message":{"role":"assistant","content":"Here is the answer."},"done":true,"done_reason":"stop","eval_count":20}`)
			}))
			defer srv.Close()
			base, _ := url.Parse(srv.URL)
			cfg := continuityConfig()
			cfg.OllamaResponseTokens = 200
			o := &OllamaBrain{cfg: cfg, client: api.NewClient(base, http.DefaultClient), model: "m"}
			stream, err := o.ThinkStream(t.Context(), "Think it through.", StreamOptions{ToolsEnabled: true})
			if err != nil {
				t.Fatal(err)
			}
			spoken, _ := drainStream(t, stream)
			result := <-stream.Done
			for i, c := range caps {
				if fmt.Sprint(c) != "200" {
					t.Fatalf("request %d num_predict = %v, want the full 200", i+1, c)
				}
			}
			if stops {
				if result.Err != nil || !strings.Contains(spoken, "Here is the answer.") || len(caps) != 2 {
					t.Fatalf("err=%v spoken=%q requests=%d", result.Err, spoken, len(caps))
				}
				return
			}
			if result.Err == nil || len(caps) != 3 {
				t.Fatalf("runaway: err=%v requests=%d, want an error after 3", result.Err, len(caps))
			}
		})
	}
}
