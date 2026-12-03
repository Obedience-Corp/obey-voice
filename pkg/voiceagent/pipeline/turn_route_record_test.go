package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/job"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/session"
)

const handOffLine = "I'll work on that and report back."

// syncBuffer is a log sink a job's goroutine and the test can both use.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// records returns the turn_trace records logged so far.
func (b *syncBuffer) records(t *testing.T) []map[string]any {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(b.buf.String(), "\n") {
		_, data, ok := strings.Cut(line, "turn_trace ")
		if !ok {
			continue
		}
		var r map[string]any
		if err := json.Unmarshal([]byte(data), &r); err != nil {
			t.Fatalf("turn_trace is not JSON: %s", line)
		}
		out = append(out, r)
	}
	return out
}

func recordOf(records []map[string]any, event string) map[string]any {
	for _, r := range records {
		if r["event"] == event {
			return r
		}
	}
	return nil
}

// After a turn, its metrics, the diagnostic log and its saved line each say
// whether a job started and which one. A reply the model wrote in the same
// words is not marked as the host's.
func TestTurnRecordsItsRouteAndJob(t *testing.T) {
	for _, tc := range []struct {
		name  string
		model *fakeBrain
	}{
		{"hand-off", &fakeBrain{route: "spawn"}},
		{"model spoke, then handed off", &fakeBrain{chunks: []string{"On it, give me a second."}, route: "spawn"}},
		{"model answered in the same words", &fakeBrain{chunks: []string{handOffLine}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model, handOff := tc.model, tc.model.route != ""
			logged := &syncBuffer{}
			log.SetOutput(logged)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			b := &continuityHistoryBrain{fakeBrain: model}
			player := newFakePlayer(time.Millisecond)
			defer player.Close()
			p := &Pipeline{Brain: b, TTS: &progressiveFakeTTS{}, Player: player, Events: events.NewBus()}
			p.AdmitInput = func(_ context.Context, input string, _ bool) (ResponseAdmission, error) {
				return ResponseAdmission{Request: input, Envelope: events.ResponseEnvelope{SessionID: "session-fixture", ResponseID: "response-fixture", PersonaID: "persona-fixture"}}, nil
			}
			worker := &slowWorker{started: make(chan struct{}), done: make(chan struct{}), reply: "plain result"}
			jobs := job.NewTable(t.Context())
			t.Cleanup(jobs.Close)
			NewAgency(p, jobs, worker, &config.Config{}, nil).Wire()

			var mu sync.Mutex
			var metrics []events.TurnMetrics
			var route events.RouteDecided
			events.Subscribe(p.Events, func(e events.TurnMetrics) { mu.Lock(); metrics = append(metrics, e); mu.Unlock() })
			events.Subscribe(p.Events, func(e events.RouteDecided) { mu.Lock(); route = e; mu.Unlock() })

			if err := p.RunTurnTextMode(t.Context(), "look through the repo and summarize it"); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(metrics) != 1 {
				t.Fatalf("%d turn metrics, want 1", len(metrics))
			}
			var saved *brain.Turn
			for i, turn := range b.snapshot.Canonical {
				if turn.Role == "assistant" && turn.Content == handOffLine {
					saved = &b.snapshot.Canonical[i]
				}
				if turn.HostLine && turn.Content != handOffLine {
					t.Fatalf("a turn holding more than the host's line is marked as the host's: %+v", turn)
				}
			}
			if !handOff {
				if metrics[0].Route != nil || route.State != "" {
					t.Fatalf("a turn the model answered recorded a route: %+v %+v", metrics[0].Route, route)
				}
				if saved != nil && (saved.HostLine || saved.JobID != "") {
					t.Fatalf("the model's own reply is marked as the host's: %+v", *saved)
				}
				if r := recordOf(logged.records(t), "turn_metrics"); r == nil || r["route"] != nil {
					t.Fatalf("logged turn_metrics %v, want one with no route", r)
				}
				return
			}

			select {
			case <-worker.started:
			case <-time.After(2 * time.Second):
				t.Fatal("worker did not start")
			}
			id := route.JobID
			got := metrics[0].Route
			if id == "" || got == nil || got.Kind != string(RouteSpawn) || got.Source != "router" || got.State != "accepted" || got.JobID != id {
				t.Fatalf("turn metrics route %+v, want an accepted spawn the model chose for job %q", got, id)
			}
			response := metrics[0].Envelope.ResponseID
			if response == "" || route.ResponseID != response {
				t.Fatalf("route response %q, turn response %q", route.ResponseID, response)
			}
			if saved == nil || !saved.HostLine || saved.JobID != id || saved.ResponseID != response {
				t.Fatalf("saved hand-off line %+v, want the host's line for job %q on response %q", saved, id, response)
			}

			close(worker.done)
			var records []map[string]any
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				if records = logged.records(t); recordOf(records, "job_finished") != nil {
					break
				}
			}
			decided := recordOf(records, "route.decided")
			if decided == nil || decided["kind"] != "spawn" || decided["state"] != "accepted" || decided["job_id"] != id || decided["response_id"] != response {
				t.Fatalf("logged route.decided %v", decided)
			}
			if r := recordOf(records, "turn_metrics"); r == nil || r["route"].(map[string]any)["job_id"] != id {
				t.Fatalf("logged turn_metrics %v, want its route to name job %q", r, id)
			}
			for _, event := range []string{"job_started", "job_finished"} {
				r := recordOf(records, event)
				if r == nil || r["job_id"] != id || r["parent_response_id"] != response || !strings.HasPrefix(r["result_response_id"].(string), "work-") {
					t.Fatalf("logged %s %v, want job %q started by response %q", event, r, id, response)
				}
			}
			for _, r := range records {
				if data, _ := json.Marshal(r); strings.Contains(string(data), "summarize") || strings.Contains(string(data), "plain result") {
					t.Fatalf("the log holds conversation text: %s", data)
				}
			}
		})
	}
}

// The marker has to survive the provider that stores the conversation and
// the session file, which is where it is read afterwards.
func TestHostLineSurvivesTheBrainAndTheSessionFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"models":[{"name":"m"}]}`)
	}))
	defer srv.Close()
	cfg := &config.Config{OllamaHost: srv.URL, OllamaModel: "m", OllamaNumCtx: 8192, ContinuityNumCtxCeil: 8192, ContinuitySoftLimitRatio: .8, ContinuityArchiveEnabled: true, MaxHistory: 40, PromptsDir: t.TempDir(), WorkDir: t.TempDir()}
	b, err := brain.NewOllama(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := brain.CloseProvider(b); err != nil {
			t.Error(err)
		}
	}()
	p := &Pipeline{Brain: b, Events: events.NewBus()}
	metrics := newTurnMetrics()
	metrics.response = events.ResponseEnvelope{SessionID: "session-fixture", ResponseID: "response-fixture", PersonaID: "persona-fixture"}
	metrics.originalInput = "look that up"
	metrics.routeTaken = &events.TurnRoute{Kind: string(RouteSpawn), Source: "router", State: "accepted", JobID: "job-fixture"}
	if err := p.appendRoutedHistory(metrics, "look that up", handOffLine); err != nil {
		t.Fatal(err)
	}
	store := session.NewStore(t.TempDir())
	sess := session.New("ollama", "m")
	if err := store.Save(sess, b.CanonicalHistory()); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(loaded.Turns); n != 2 {
		t.Fatalf("%d saved turns, want the request and the host's line", n)
	}
	if line := loaded.Turns[1]; line.Content != handOffLine || !line.HostLine || line.JobID != "job-fixture" || line.ResponseID != "response-fixture" {
		t.Fatalf("reloaded hand-off line %+v", line)
	}
	if request := loaded.Turns[0]; request.HostLine || request.JobID != "" {
		t.Fatalf("the request is marked as the host's: %+v", request)
	}
}
