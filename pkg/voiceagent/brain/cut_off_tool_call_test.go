package brain

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ollama/ollama/api"
)

// A thinking model can reach its output limit while still working toward a
// tool call. The conversation has room, so it continues without a summary,
// with the turn's tools, and the call it makes then runs.
func TestReplyCutOffBeforeAToolCallContinuesWithTheCall(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("cobalt"), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var requests []api.ChatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		mu.Lock()
		requests = append(requests, req)
		n := len(requests)
		mu.Unlock()
		switch n {
		case 1:
			_, _ = io.WriteString(w, `{"message":{"role":"assistant","thinking":"I should read the notes first."},"done":true,"done_reason":"length","prompt_eval_count":900,"eval_count":2048}`+"\n")
		case 2:
			_, _ = io.WriteString(w, `{"message":{"role":"assistant","tool_calls":[{"id":"call-1","function":{"name":"read_file","arguments":{"path":"notes.txt"}}}]},"done":true,"done_reason":"stop"}`+"\n")
		default:
			_, _ = io.WriteString(w, `{"message":{"role":"assistant","content":"The notes say cobalt."},"done":true,"done_reason":"stop"}`+"\n")
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	cfg := continuityConfig()
	cfg.OllamaNumCtx, cfg.ContinuityNumCtxCeil = 131072, 131072
	o := &OllamaBrain{cfg: cfg, client: api.NewClient(base, http.DefaultClient), workDir: dir, model: "m"}
	stream, err := o.ThinkStream(t.Context(), "What do the notes say?", StreamOptions{ToolsEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	spoken, _ := drainStream(t, stream)
	if result := <-stream.Done; result.Err != nil {
		t.Fatal(result.Err)
	}
	if !strings.Contains(spoken, "cobalt") {
		t.Fatalf("spoken = %q", spoken)
	}
	if len(requests) != 3 {
		t.Fatalf("requests = %d, want the cut-off reply, its continuation and the answer", len(requests))
	}
	for i, req := range requests {
		if strings.Contains(req.Messages[len(req.Messages)-1].Content, "Summarize the conversation") {
			t.Fatalf("request %d compacted a conversation that had room", i+1)
		}
	}
	if len(requests[1].Tools) == 0 {
		t.Fatal("the continuation withdrew the turn's tools")
	}
}
