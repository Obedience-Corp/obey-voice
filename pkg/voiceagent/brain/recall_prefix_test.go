package brain

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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

// toolLoop runs one turn whose first rounds each read a file, and
// returns its requests.
func toolLoop(t *testing.T, cfg *config.Config, opts StreamOptions, streaming bool, input string, rounds int, beforeEach func(n int)) []api.ChatRequest {
	t.Helper()
	dir := t.TempDir()
	for i := 1; i <= rounds; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d.txt", i)), []byte(fmt.Sprintf("file %d", i)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	var reqs []api.ChatRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			_, _ = w.Write([]byte(`{"capabilities":["completion","tools"]}`))
			return
		}
		var req api.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		reqs = append(reqs, req)
		n := len(reqs)
		mu.Unlock()
		if beforeEach != nil {
			beforeEach(n)
		}
		resp := answerResponse("done")
		if n <= rounds {
			resp = toolResponse(readFileCall(fmt.Sprintf("f%d.txt", n)))
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()
	host, _ := url.Parse(server.URL)
	o := &OllamaBrain{client: api.NewClient(host, server.Client()), model: "fixture", workDir: dir, cfg: cfg}
	if streaming {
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
	mu.Lock()
	defer mu.Unlock()
	return append([]api.ChatRequest(nil), reqs...)
}

func assertExtends(t *testing.T, reqs []api.ChatRequest) {
	t.Helper()
	for i := 1; i < len(reqs); i++ {
		for k := range reqs[i-1].Messages {
			a, _ := json.Marshal(reqs[i-1].Messages[k])
			b, _ := json.Marshal(reqs[i].Messages[k])
			if string(a) != string(b) {
				t.Fatalf("request %d changed message %d of the one before:\n%s\n%s", i+1, k, a, b)
			}
		}
	}
}

// The local time beside the request is the turn's: a tool loop that runs
// past a minute does not rewrite the request its rounds follow.
func TestToolLoopKeepsTheTurnsTimeLine(t *testing.T) {
	start := time.Date(2026, 12, 4, 19, 4, 58, 0, time.UTC)
	now := start
	defer func(prev func() time.Time) { requestClock = prev }(requestClock)
	requestClock = func() time.Time { return now }
	cfg := &config.Config{MaxHistory: 100, OllamaNumCtx: 32768, ActivePersona: "ember", AgentName: "Ember", VoiceTimers: true}
	reqs := toolLoop(t, cfg, StreamOptions{ToolsEnabled: true, RouterToolsPolicy: RouterToolsDirect, Timers: true}, true, "Read the files.", 3, func(n int) { now = start.Add(time.Duration(n) * time.Minute) })
	if len(reqs) != 4 || !strings.Contains(reqs[0].Messages[len(reqs[0].Messages)-1].Content, "7:04 PM") {
		t.Fatalf("requests=%d last=%q", len(reqs), tail(reqs[0].Messages[len(reqs[0].Messages)-1].Content))
	}
	assertExtends(t, reqs)
}

// Under context pressure the turns dropped for room go to the archive, and a
// turn asking about earlier work is shown them.
func TestRecallCoversTurnsDroppedDuringTheTurn(t *testing.T) {
	cfg := continuityConfig()
	cfg.OllamaNumCtx, cfg.ContinuityNumCtxCeil, cfg.ActivePersona = 2048, 2048, "ember"
	o := &OllamaBrain{cfg: cfg}
	var turns []Turn
	for i := range 6 {
		turns = append(turns, Turn{Role: "user", Content: fmt.Sprintf("Topic %d: %s", i, strings.Repeat("words ", 200))}, Turn{Role: "assistant", PersonaID: "ember", Content: fmt.Sprintf("Answer %d.", i)})
	}
	o.LoadHistory(turns)
	o.appendMessage(api.Message{Role: "user", Content: "What did we cover earlier?"}, nil)
	_ = o.recallNotes() // the budget check reads the recall block before dropping
	o.fitContext("", 0, 0)
	if len(o.ContinuityArchive()) == 0 {
		t.Fatal("fixture dropped nothing")
	}
	var recall string
	for _, m := range o.buildMessages("") {
		if m.ToolName == "recall_context" {
			recall = m.Content
		}
	}
	if !strings.Contains(recall, "Topic 0") {
		t.Fatalf("recall missed the dropped turns: %q", recall)
	}
}

// Reasoning sent back within a turn is dropped before any tool result is cut.
func TestContextPressureDropsReasoningBeforeToolResults(t *testing.T) {
	cfg := continuityConfig()
	cfg.OllamaNumCtx, cfg.ContinuityNumCtxCeil = 2048, 2048
	o := &OllamaBrain{cfg: cfg}
	result := strings.Repeat("result ", 300)
	o.appendMessage(api.Message{Role: "user", Content: "Read it."}, nil)
	o.appendMessage(api.Message{Role: "assistant", Thinking: strings.Repeat("reasoning ", 900), ToolCalls: readFileCall("f.txt")}, nil)
	o.appendMessage(api.Message{Role: "tool", ToolName: "read_file", Content: result}, nil)
	o.fitContext("", 0, 0)
	if o.history[1].Thinking != "" || o.history[2].Content != result {
		t.Fatalf("thinking=%d result cut=%v", len(o.history[1].Thinking), o.history[2].Content != result)
	}
}

func tail(s string) string { return s[max(0, len(s)-200):] }

// A turn that ran a tool keeps the lines its input was sent with, and its tool
// calls keep their reasoning, so the next turn's request repeats its last one
// whole and the server reads only what follows. A turn without a tool result
// is short to read again, and its input goes back to what was said.
func TestNextTurnRepeatsAToolTurnWhole(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f1.txt"), []byte("file 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var reqs []api.ChatRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			_, _ = w.Write([]byte(`{"capabilities":["completion","tools"]}`))
			return
		}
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
		if n == 1 {
			resp = toolResponse(readFileCall("f1.txt"))
			resp.Message.Thinking = "I should read it."
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()
	host, _ := url.Parse(server.URL)
	o := &OllamaBrain{client: api.NewClient(host, server.Client()), model: "fixture", workDir: dir,
		cfg: &config.Config{MaxHistory: 100, OllamaNumCtx: 32768, ActivePersona: "ember", AgentName: "Ember", VoiceTimers: true}}
	opts := StreamOptions{ToolsEnabled: true, RouterToolsPolicy: RouterToolsDirect, Timers: true}
	for _, input := range []string{"Read f1.txt.", "Thanks.", "Bye."} {
		stream, err := o.ThinkStream(t.Context(), input, opts)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = drainStream(t, stream)
		if err := (<-stream.Done).Err; err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 4 {
		t.Fatalf("requests = %d", len(reqs))
	}
	// Turn 1's two rounds, then turn 2's request.
	assertExtends(t, reqs[:3])
	if call := reqs[2].Messages[2]; len(call.ToolCalls) != 1 || call.Thinking != "I should read it." {
		t.Fatalf("the next turn sent the tool call as %+v", call)
	}
	// Turn 2 had no tool result: turn 3 sends its input as it was said.
	if got := reqs[3].Messages[5]; got.Role != "user" || got.Content != "Thanks." {
		t.Fatalf("turn 2's input in turn 3 = %q", got.Content)
	}
	if !strings.Contains(reqs[3].Messages[1].Content, "[Local date and time now:") {
		t.Fatal("turn 1's input lost its lines")
	}
}
