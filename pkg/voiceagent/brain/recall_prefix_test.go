package brain

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/continuity"
	"github.com/ollama/ollama/api"
)

// Every round of a tool loop archives a note. Nothing placed before the
// request may change with it, or each round's request stops being an
// extension of the last one and Ollama reads the whole tool loop again: not
// the recall block a turn asking about earlier work is shown, and not, for a
// background job, the archive notes only /compact's summary is sent.
func TestToolLoopRequestsExtendTheLastOneWhenRecallIsShown(t *testing.T) {
	dir := t.TempDir()
	for i := 1; i <= 4; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d.txt", i)), []byte(fmt.Sprintf("file %d", i)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	var reqs []api.ChatRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		reqs = append(reqs, req)
		n := len(reqs)
		mu.Unlock()
		resp := answerResponse("done")
		if n <= 4 {
			resp = toolResponse(readFileCall(fmt.Sprintf("f%d.txt", n)))
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()
	host, _ := url.Parse(server.URL)
	for _, c := range []struct{ worker, streaming, jobOptions bool }{{true, false, true}, {true, false, false}, {true, true, false}, {false, false, false}, {false, true, false}} {
		worker := c.worker
		opts := StreamOptions{ToolsEnabled: true}
		if c.jobOptions {
			opts = WorkerStreamOptions(true)
		}
		mu.Lock()
		reqs = nil
		mu.Unlock()
		o := &OllamaBrain{client: api.NewClient(host, server.Client()), model: "fixture", workDir: dir, cfg: &config.Config{
			MaxHistory: 100, OllamaNumCtx: 32768, IsWorker: worker, ActivePersona: "ember", AgentName: "Ember",
			ContinuityProjectionEnabled: true, ContinuityArchiveEnabled: true}}
		if !c.jobOptions {
			o.archive.Add(continuity.Entry{Summary: "[tool:lookup] an earlier result"})
		}
		input := "Read the files again, as you did earlier."
		if c.streaming {
			stream, err := o.ThinkStream(t.Context(), input, opts)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = drainStream(t, stream)
			if err := (<-stream.Done).Err; err != nil {
				t.Fatal(err)
			}
		} else if _, err := o.ThinkFull(t.Context(), input, opts); err != nil {
			t.Fatal(err)
		}
		if !c.jobOptions && !hasRecall(reqs[0]) {
			t.Fatalf("%+v: the first request carried no recall block", c)
		}
		if len(reqs) != 5 {
			t.Fatalf("%+v: %d requests", c, len(reqs))
		}
		for i := 1; i < len(reqs); i++ {
			prev, cur := reqs[i-1].Messages, reqs[i].Messages
			for k := range prev {
				a, _ := json.Marshal(prev[k])
				b, _ := json.Marshal(cur[k])
				if string(a) != string(b) {
					t.Fatalf("%+v: request %d changed message %d of the one before:\n%s\n%s", c, i+1, k, a, b)
				}
			}
		}
	}
}

func hasRecall(req api.ChatRequest) bool {
	for _, m := range req.Messages {
		if m.ToolName == "recall_context" {
			return true
		}
	}
	return false
}
