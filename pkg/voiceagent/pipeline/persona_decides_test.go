package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/decision"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/job"
)

// withTiers turns on tiered workers with the named tiers enabled, each
// assigned to the harness's own fixture server.
func withTiers(enabled ...config.WorkerTierName) harnessOption {
	return func(c *config.Config) {
		w := tierTestConfig().VoiceWorkers
		host := c.OllamaHost
		w.Tiers.Simple.Assignment.EndpointRef = &host
		simple := w.Clone().Tiers.Simple
		w.Tiers.Medium, w.Tiers.Complex = simple, w.Clone().Tiers.Simple
		w.Tiers.Simple.Enabled = slices.Contains(enabled, config.WorkerTierSimple)
		w.Tiers.Medium.Enabled = slices.Contains(enabled, config.WorkerTierMedium)
		w.Tiers.Complex.Enabled = slices.Contains(enabled, config.WorkerTierComplex)
		c.VoiceWorkers = w
	}
}

// capturePlans records the worker plan of every admitted tiered job.
func capturePlans(h *personaControlHarness) chan *config.WorkerPlan {
	plans := make(chan *config.WorkerPlan, 4)
	h.a.planFactory = func(_ context.Context, _ *config.Config, plan *config.WorkerPlan) (brain.Provider, error) {
		plans <- plan
		return &lifecycleWorker{reply: "done"}, nil
	}
	return plans
}

func handOffSchema(t *testing.T, req api.ChatRequest) api.ToolFunction {
	t.Helper()
	for _, tool := range req.Tools {
		if tool.Function.Name == "start_background_work" {
			return tool.Function
		}
	}
	t.Fatalf("start_background_work not offered: %+v", req.Tools)
	return api.ToolFunction{}
}

// In tiered mode the persona keeps its own tools: a reminder is its timer,
// set on its turn, not a route or a job.
func TestTieredPersonaSetsItsOwnTimer(t *testing.T) {
	for _, voice := range []bool{true, false} {
		h := newTimerHarness(t, withTiers(config.WorkerTierSimple, config.WorkerTierComplex))
		r := h.turn(voice, "Remind me about the tea in ten minutes.", replies(batch(timerToolCall("action", "set", "in", "10m", "label", "tea"))))
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.chats != 1 || !slices.Contains(r.tools[0], "timer") || !slices.Contains(r.tools[0], "start_background_work") || slices.Contains(r.tools[0], "route") {
			t.Fatalf("voice %t: requests = %d, tools = %q", voice, r.chats, r.tools)
		}
		if want := []string{"Timer set for 10 minutes: tea."}; !slices.Equal(r.spoken, want) || r.jobs != 0 {
			t.Fatalf("voice %t: spoken = %q, jobs = %d", voice, r.spoken, r.jobs)
		}
		if list := h.p.Timers.List(); len(list) != 1 || list[0].Label != "tea" {
			t.Fatalf("voice %t: timers = %+v", voice, list)
		}
	}
}

// The persona picks the worker tier of its hand-off from the enabled tiers. A
// missing or unknown tier goes to the lowest enabled tier and is not refused.
func TestTieredHandOffRunsOnTheTierThePersonaPicks(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled []config.WorkerTierName
		args    []string
		want    config.WorkerTierName
	}{
		{"complex", []config.WorkerTierName{config.WorkerTierSimple, config.WorkerTierComplex}, []string{"tier", "complex"}, config.WorkerTierComplex},
		{"missing", []config.WorkerTierName{config.WorkerTierMedium, config.WorkerTierComplex}, nil, config.WorkerTierMedium},
		{"not enabled", []config.WorkerTierName{config.WorkerTierSimple, config.WorkerTierComplex}, []string{"tier", "medium"}, config.WorkerTierSimple},
		{"unknown", []config.WorkerTierName{config.WorkerTierSimple, config.WorkerTierComplex}, []string{"tier", "huge"}, config.WorkerTierSimple},
		{"only tier", []config.WorkerTierName{config.WorkerTierComplex}, nil, config.WorkerTierComplex},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newPersonaControlHarness(t, withTiers(tc.enabled...))
			plans := capturePlans(h)
			routes := make(chan events.RouteDecided, 4)
			events.Subscribe(h.p.Events, func(e events.RouteDecided) { routes <- e })
			args := append([]string{"task", "Survey the build scripts and report what each one does."}, tc.args...)
			r := h.turn(false, "Go through the build scripts in the background.", replies(batch(toolCall("start_background_work", args...))))
			if r.err != nil {
				t.Fatal(r.err)
			}
			h.mu.Lock()
			schema := handOffSchema(t, h.lastRequest)
			h.mu.Unlock()
			tier, offered := schema.Parameters.Properties.Get("tier")
			if len(tc.enabled) == 1 {
				if offered {
					t.Fatalf("one tier enabled, yet the hand-off asks for one: %+v", tier)
				}
			} else {
				var enum []string
				for _, v := range tier.Enum {
					enum = append(enum, fmt.Sprint(v))
				}
				want := make([]string, len(tc.enabled))
				for i, name := range tc.enabled {
					want[i] = string(name)
				}
				if !offered || !slices.Equal(enum, want) {
					t.Fatalf("tier enum = %q, want %q", enum, want)
				}
			}
			select {
			case route := <-routes:
				if route.Kind != string(RouteSpawn) || route.State != "accepted" || route.Tier != string(tc.want) {
					t.Fatalf("route = %+v, want an accepted spawn on %s", route, tc.want)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("no route decided")
			}
			select {
			case plan := <-plans:
				if plan.Tier != tc.want {
					t.Fatalf("job admitted on %s, want %s", plan.Tier, tc.want)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("no worker admitted")
			}
		})
	}
}

// A hand-off the persona makes by calling a worker tool, not
// start_background_work, still names a tier, so admission does not refuse it.
func TestTieredWorkerToolHandOffTakesTheLowestTier(t *testing.T) {
	h := newPersonaControlHarness(t, withTiers(config.WorkerTierMedium, config.WorkerTierComplex))
	plans := capturePlans(h)
	r := h.turn(false, "Look up the tide tables.", replies(batch(toolCall("web_search", "query", "tide tables"))))
	if r.err != nil {
		t.Fatal(r.err)
	}
	select {
	case plan := <-plans:
		if plan.Tier != config.WorkerTierMedium {
			t.Fatalf("job admitted on %s, want medium", plan.Tier)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("no worker admitted; notices %q", r.notices)
	}
}

// An explicit route_only setting keeps the route tool under tiered workers.
func TestTieredExplicitRouteOnlyKeepsTheRouteTool(t *testing.T) {
	h := newPersonaControlHarness(t, withTiers(config.WorkerTierSimple), func(c *config.Config) { c.VoiceRouterTools = "route_only" })
	h.p.RouterToolsPolicy = brain.RouterToolsRouteOnly
	r := h.turn(false, "Hello there.", nil)
	if r.err != nil {
		t.Fatal(r.err)
	}
	if len(r.tools) == 0 || !slices.Equal(r.tools[0], []string{"route"}) {
		t.Fatalf("tools = %q, want only route", r.tools)
	}
}

// With tiered workers the persona decides: the optional work decision is not
// asked, and the persona's own turn answers.
func TestTieredWorkDecisionDoesNotHandOffBeforeThePersona(t *testing.T) {
	for _, voice := range []bool{false, true} {
		var decisionCalls, modelCalls, workers atomic.Int32
		liveServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/tags" {
				fmt.Fprint(w, `{"models":[{"name":"fixture"}]}`)
				return
			}
			_, _ = io.Copy(io.Discard, r.Body)
			if r.URL.Path != "/api/chat" {
				fmt.Fprint(w, `{}`)
				return
			}
			modelCalls.Add(1)
			fmt.Fprint(w, `{"done":true,"message":{"role":"assistant","content":"The version is in the terminal."}}`)
		}))
		defer liveServer.Close()
		decisionServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			decisionCalls.Add(1)
			one := 1.0
			probs := map[string]float64{"none": 0, "simple": 1, "medium": 0, "complex": 0}
			_ = json.NewEncoder(w).Encode(decision.Response{Answers: map[string]decision.Answer{"work": {Noul: &one}, "tier": {Choice: "simple", Confidence: &one, Probabilities: probs}}})
		}))
		defer decisionServer.Close()
		cfg := tierTestConfig()
		cfg.OllamaHost, cfg.OllamaModel, cfg.VoiceToolsEnabled = liveServer.URL, "fixture", true
		cfg.PromptsDir, cfg.WorkDir = t.TempDir(), t.TempDir()
		b, err := brain.NewOllama(cfg)
		if err != nil {
			t.Fatal(err)
		}
		const input = "Set a reminder to check the Git version."
		p := &Pipeline{Brain: b, STT: &fakeSTT{text: input}, Events: events.NewBus(), VoiceToolsEnabled: true, RouterToolsPolicy: brain.RouterToolsDirect}
		p.SetOutputMuted(true)
		if err := p.BeginConversationIdentity("decision-test"); err != nil {
			t.Fatal(err)
		}
		jobs := job.NewTable(t.Context())
		a := NewAgency(p, jobs, nil, cfg, nil)
		a.Wire()
		a.planFactory = func(context.Context, *config.Config, *config.WorkerPlan) (brain.Provider, error) {
			workers.Add(1)
			return &lifecycleWorker{reply: "done"}, nil
		}
		provider, err := decision.NewSystemOne(decision.SystemOneConfig{Provider: "local", Endpoint: decisionServer.URL + "/v1/systemone"})
		if err != nil {
			t.Fatal(err)
		}
		p.Decisions.Configure(decision.Options{Policy: decision.WorkPolicy{Evaluator: provider}, Budget: 10 * time.Second, VoiceWork: true, TextWork: true})
		p.AdmitInput = func(_ context.Context, text string, _ bool) (ResponseAdmission, error) {
			// Give a started decision time to finish, as a slow persona would.
			time.Sleep(50 * time.Millisecond)
			return ResponseAdmission{Request: text}, nil
		}
		if voice {
			_, err = p.RunTurn(t.Context())
		} else {
			err = p.RunTurnTextMode(t.Context(), input)
		}
		if err != nil {
			t.Fatal(err)
		}
		if decisionCalls.Load() != 0 || workers.Load() != 0 || len(jobs.Status()) != 0 || modelCalls.Load() != 1 {
			t.Fatalf("voice %t: decision calls %d, workers %d, jobs %d, persona requests %d", voice, decisionCalls.Load(), workers.Load(), len(jobs.Status()), modelCalls.Load())
		}
		p.Decisions.Close()
		jobs.Close()
		_ = b.Close()
	}
}

// Under the strict tiered policy the persona keeps its conversation tools and
// the hand-off, but not shell, network or delegation tools.
func TestStrictTieredPersonaKeepsItsConversationTools(t *testing.T) {
	strict := func(c *config.Config) {
		daily := int64(1_000_000)
		c.VoiceWorkers.Policy.ChargePolicy, c.VoiceWorkers.Policy.DailyChargeMicroUSD = "strict", &daily
		c.DelegationEnabled = true
	}
	for _, voice := range []bool{true, false} {
		h := newTimerHarness(t, withTiers(config.WorkerTierSimple, config.WorkerTierComplex), strict)
		r := h.turn(voice, "Remind me about the tea in ten minutes.", replies(batch(timerToolCall("action", "set", "in", "10m", "label", "tea"))))
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.chats != 1 || !slices.Contains(r.tools[0], "timer") || !slices.Contains(r.tools[0], "start_background_work") {
			t.Fatalf("voice %t: requests = %d, tools = %q", voice, r.chats, r.tools)
		}
		for _, excluded := range []string{"route", "run_command", "web_search", "fetch_url", "agent_delegate", "agent_cancel", "agent_delegations", "generate_image"} {
			if slices.Contains(r.tools[0], excluded) {
				t.Fatalf("voice %t: strict turn offered %s: %q", voice, excluded, r.tools[0])
			}
		}
		if list := h.p.Timers.List(); len(list) != 1 || list[0].Label != "tea" || r.jobs != 0 {
			t.Fatalf("voice %t: timers = %+v, jobs = %d", voice, list, r.jobs)
		}
	}
}
