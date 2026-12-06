package pipeline

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/ollama/ollama/api"
)

// slowReadServer answers like Ollama reading a long prompt: nothing comes
// back from a chat request for the duration read holds, then the reply
// streams.
func slowReadServer(t *testing.T, read *atomic.Int64) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			_, _ = w.Write([]byte(`{"models":[{"name":"fixture:latest"}]}`))
			return
		}
		var req api.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		select {
		case <-time.After(time.Duration(read.Load())):
		case <-r.Context().Done():
			return
		}
		enc := json.NewEncoder(w)
		if len(req.Format) > 0 {
			_ = enc.Encode(api.ChatResponse{Message: api.Message{Role: "assistant", Content: "{}"}, Done: true, DoneReason: "stop"})
			return
		}
		for word := range strings.FieldsSeq(spanReply) {
			_ = enc.Encode(api.ChatResponse{Message: api.Message{Role: "assistant", Content: word + " "}})
		}
		_ = enc.Encode(api.ChatResponse{Done: true, DoneReason: "stop"})
	}))
	t.Cleanup(server.Close)
	return server
}

func lastRequestEnd(t *testing.T, spans func() []events.PipelineTrace) (purpose, status string) {
	t.Helper()
	byID, order := requestsByID(t, spans())
	if len(order) == 0 {
		t.Fatal("no model request was traced")
	}
	end := byID[order[len(order)-1]].end.Span
	return end.Request.Purpose, end.Status
}

// A model that sends nothing while it reads a long prompt is working, not
// stalled: the turn's idle limit does not run until the reply starts.
func TestTurnWaitsForAModelReadingALongPrompt(t *testing.T) {
	var read atomic.Int64
	read.Store(int64(400 * time.Millisecond))
	p, _, spans := modelRequestPipeline(t, slowReadServer(t, &read), func(c *config.Config) { c.VoiceToolsEnabled = false })
	p.VoiceToolsEnabled = false
	p.BrainTurnTimeout = 100 * time.Millisecond
	if err := p.RunTurnTextMode(t.Context(), spanPrompt); err != nil {
		t.Fatal(err)
	}
	if purpose, status := lastRequestEnd(t, spans); purpose != brain.PurposeReply || status != "completed" {
		t.Fatalf("reply request ended %s/%s, want %s/completed", purpose, status, brain.PurposeReply)
	}
}

// Compaction sends the whole conversation, so its summary request is the
// longest read of all; the idle limit must not stop it either.
func TestCompactionWaitsForAModelReadingALongPrompt(t *testing.T) {
	var read atomic.Int64
	p, _, spans := modelRequestPipeline(t, slowReadServer(t, &read), func(c *config.Config) { c.VoiceToolsEnabled = false })
	p.VoiceToolsEnabled = false
	p.BrainTurnTimeout = 100 * time.Millisecond
	p.CompactPrompt = "Summarize the conversation."
	if err := p.RunTurnTextMode(t.Context(), spanPrompt); err != nil {
		t.Fatal(err)
	}
	read.Store(int64(400 * time.Millisecond))
	if err := p.CompactConversation(t.Context()); err != nil {
		t.Fatalf("compaction: %v", err)
	}
	if purpose, status := lastRequestEnd(t, spans); purpose != brain.PurposeCompaction || status != "completed" {
		t.Fatalf("compaction request ended %s/%s, want %s/completed", purpose, status, brain.PurposeCompaction)
	}
}

// Once a reply has started, silence counts again: the clock restarts with
// the whole limit when the read ends and fires if nothing follows.
func TestIdleClockPausesWhileReadingAndRunsAfter(t *testing.T) {
	limit := 50 * time.Millisecond
	fired := make(chan struct{})
	c := newIdleClock(limit, func() { close(fired) })
	defer c.stop()
	c.reading(true)
	c.touch()
	select {
	case <-fired:
		t.Fatal("the clock fired while a request read its prompt")
	case <-time.After(4 * limit):
	}
	c.reading(false)
	select {
	case <-fired:
	case <-time.After(20 * limit):
		t.Fatal("the clock did not run once the read ended")
	}
}

// A slot wait ending does not restart the clock while a read is still going,
// and the other way round.
func TestIdleClockStaysPausedUntilEveryPauseEnds(t *testing.T) {
	limit := 50 * time.Millisecond
	fired := make(chan struct{})
	c := newIdleClock(limit, func() { close(fired) })
	defer c.stop()
	c.slotWait(true)
	c.reading(true)
	c.slotWait(false)
	select {
	case <-fired:
		t.Fatal("the clock fired while a read was still going")
	case <-time.After(4 * limit):
	}
	c.reading(false)
	select {
	case <-fired:
	case <-time.After(20 * limit):
		t.Fatal("the clock did not run once both pauses ended")
	}
}

// Nested limits on one context hear the same requests, so an outer limit is
// paused by a read an inner caller's request makes.
func TestNestedBrainTimeoutsShareTheModelActivity(t *testing.T) {
	p := &Pipeline{BrainTurnTimeout: time.Hour}
	outer, cancelOuter := p.withBrainTimeout(t.Context())
	defer cancelOuter()
	inner, cancelInner := p.withBrainTimeout(outer)
	defer cancelInner()
	_, a := brain.WithModelActivity(outer)
	_, b := brain.WithModelActivity(inner)
	if a != b {
		t.Fatal("nested limits watch different model activity")
	}
}
