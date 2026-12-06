package pipeline

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/job"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/work"
)

func tierTestConfig() *config.Config {
	w := config.DefaultVoiceWorkers()
	w.Mode, w.Revision = config.WorkerModeTiered, 7
	host := "http://127.0.0.1:11434"
	w.Tiers.Simple.Enabled = true
	w.Tiers.Simple.Revision = 3
	w.Tiers.Simple.Assignment = &config.WorkerAssignment{Provider: "ollama", Model: "first:7b", EndpointRef: &host, Billing: config.WorkerBillingLocal}
	return &config.Config{BrainProvider: "ollama", ActivePersona: "samantha", VoiceWorkers: w}
}

func TestTieredQueuePinsPlanAcrossSettingsAndPersonaReplacement(t *testing.T) {
	cfg := tierTestConfig()
	assignment := *cfg.VoiceWorkers.Tiers.Simple.Assignment
	assignment.Model = "persona-first"
	cfg.WorkDir = "/synthetic/persona-a"
	cfg.PersonaWorkerTiers = &config.WorkerTierOverrides{Simple: &config.WorkerTierOverride{Assignment: &assignment}}
	jobs := job.NewTable(context.Background(), job.WithMaxConcurrent(1))
	defer jobs.Close()
	p := &Pipeline{Events: events.NewBus()}
	a := NewAgency(p, jobs, nil, cfg, nil)
	a.Wire()
	if err := a.EnableConversationWork("shared-chat", nil, cfg, nil); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := a.CloseWork(); err != nil {
			t.Error(err)
		}
	}()
	originalScope := a.WorkSnapshot().Scope
	block := make(chan struct{})
	started := make(chan struct{})
	if _, err := jobs.Start(context.Background(), job.Spec{Task: "occupy slot", Run: func(ctx context.Context) (string, error) {
		close(started)
		select {
		case <-block:
			return "done", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}}); err != nil {
		t.Fatal(err)
	}
	<-started
	type built struct {
		plan   *config.WorkerPlan
		origin string
	}
	plans := make(chan built, 2)
	a.planFactory = func(_ context.Context, c *config.Config, plan *config.WorkerPlan) (brain.Provider, error) {
		plans <- built{plan, c.ActivePersona + ":" + c.WorkDir}
		return &lifecycleWorker{reply: "finished"}, nil
	}
	spawn := func(label string) {
		metrics := newTurnMetrics()
		a.HandleRoute(context.Background(), p.newTurnConductor(metrics), metrics, RouteDecision{Kind: RouteSpawn, Tier: config.WorkerTierSimple, Transcript: label})
	}
	spawn("inspect the first task")
	if len(plans) != 0 {
		t.Fatal("queued job constructed its provider before dispatch")
	}
	saved := a.WorkSnapshot()
	if len(saved.Jobs) != 1 || saved.Jobs[0].Config["worker_revision"] != "7" || saved.Jobs[0].Config["worker_tier"] != "simple" {
		t.Fatalf("persisted admission lacks pinned plan: %+v", saved.Jobs)
	}
	next := cfg.VoiceWorkers.Clone()
	next.Revision, next.Tiers.Simple.Revision = 8, 4
	next.Tiers.Simple.Assignment.Model = "second:8b"
	if err := a.ApplyWorkerSettings(next); err != nil {
		t.Fatal(err)
	}
	// The prepared persona still carries revision 7. It cannot restore that
	// policy over the Settings commit, and it cannot relabel the queued job.
	stalePersona := cfg.Clone()
	stalePersona.ActivePersona = "santa"
	stalePersona.WorkDir = "/synthetic/persona-b"
	stalePersona.PersonaWorkerTiers.Simple.Assignment.Model = "persona-second"
	a.ReplaceWorker(nil, stalePersona, nil)
	if a.WorkSnapshot().Scope != originalScope {
		t.Fatal("persona replacement changed conversation scope")
	}
	spawn("inspect the second task")
	close(block)
	// The two jobs load different models, so both may start at once; each
	// must still run on the plan and persona it was queued with.
	want := map[string]built{
		"persona-first":  {&config.WorkerPlan{ConfigRevision: 7}, "samantha:/synthetic/persona-a"},
		"persona-second": {&config.WorkerPlan{ConfigRevision: 8}, "santa:/synthetic/persona-b"},
	}
	for range 2 {
		select {
		case got := <-plans:
			w, ok := want[got.plan.Assignment.Model]
			if !ok || got.plan.ConfigRevision != w.plan.ConfigRevision || got.origin != w.origin {
				t.Fatalf("job ran on plan %+v from %q", got.plan, got.origin)
			}
			delete(want, got.plan.Assignment.Model)
		case <-time.After(3 * time.Second):
			t.Fatal("queued work did not dispatch")
		}
	}
}

func TestTieredAdmissionRejectsMissingDisabledAndPaidAssignments(t *testing.T) {
	for _, scenario := range []string{"missing tier", "disabled", "paid", "spoofed local"} {
		t.Run(scenario, func(t *testing.T) {
			cfg := tierTestConfig()
			tier := config.WorkerTierSimple
			switch scenario {
			case "missing tier":
				tier = ""
			case "disabled":
				cfg.VoiceWorkers.Tiers.Simple.Enabled = false
			case "paid":
				cfg.VoiceWorkers.Tiers.Simple.Assignment.Billing = config.WorkerBillingMetered
			case "spoofed local":
				cfg.VoiceWorkers.Tiers.Simple.Assignment.Provider = "grok"
			}
			jobs := job.NewTable(context.Background())
			defer jobs.Close()
			p := &Pipeline{Events: events.NewBus()}
			a := NewAgency(p, jobs, &lifecycleWorker{}, cfg, nil)
			a.Wire()
			a.planFactory = func(context.Context, *config.Config, *config.WorkerPlan) (brain.Provider, error) {
				t.Error("invalid assignment dispatched")
				return nil, errors.New("unexpected")
			}
			metrics := newTurnMetrics()
			a.HandleRoute(context.Background(), p.newTurnConductor(metrics), metrics, RouteDecision{Kind: RouteSpawn, Tier: tier, Transcript: "inspect these changes"})
			if len(jobs.Status()) != 0 {
				t.Fatal("invalid assignment admitted a job")
			}
		})
	}
}

func TestWorkerSettingsPublicationClonesAndRejectsStaleEditors(t *testing.T) {
	a := NewAgency(nil, nil, nil, tierTestConfig(), nil)
	next := a.WorkerSettings()
	next.Revision++
	if err := a.ApplyWorkerSettings(next); err != nil {
		t.Fatal(err)
	}
	next.Tiers.Simple.Assignment.Model = "uncommitted"
	if a.WorkerSettings().Tiers.Simple.Assignment.Model == "uncommitted" {
		t.Fatal("published policy aliases draft")
	}
	if err := a.ApplyWorkerSettings(next); !errors.Is(err, config.ErrWorkerRevisionConflict) {
		t.Fatalf("conflicting same revision = %v", err)
	}
	if err := a.ApplyWorkerSettings(tierTestConfig().VoiceWorkers); !errors.Is(err, config.ErrWorkerRevisionConflict) {
		t.Fatalf("stale revision = %v", err)
	}
}

type tierToolOptionsWorker struct {
	opts chan brain.StreamOptions
}

func (w *tierToolOptionsWorker) ThinkStream(context.Context, string, brain.StreamOptions) (*brain.Stream, error) {
	return nil, errors.New("unused")
}
func (w *tierToolOptionsWorker) ThinkFull(_ context.Context, _ string, opts brain.StreamOptions) (string, error) {
	w.opts <- opts
	return "done", nil
}
func (w *tierToolOptionsWorker) ClearHistory()            {}
func (w *tierToolOptionsWorker) History() []brain.Turn    { return nil }
func (w *tierToolOptionsWorker) LoadHistory([]brain.Turn) {}

func TestTieredPlannedWorkerRunsWithToolsWhenConversationToolsDisabled(t *testing.T) {
	cfg := tierTestConfig()
	cfg.VoiceToolsEnabled = false
	jobs := job.NewTable(context.Background())
	defer jobs.Close()
	a := NewAgency(nil, jobs, nil, cfg, nil)
	worker := &tierToolOptionsWorker{opts: make(chan brain.StreamOptions, 1)}
	a.planFactory = func(_ context.Context, got *config.Config, _ *config.WorkerPlan) (brain.Provider, error) {
		if got.VoiceToolsEnabled {
			t.Fatal("planned worker factory received conversation tools enabled")
		}
		return worker, nil
	}
	_, admitted, plan, err := a.admitWorker(config.WorkerTierSimple)
	if err != nil || admitted == nil || plan == nil {
		t.Fatalf("admitWorker = %v, cfg=%+v, plan=%+v", err, admitted, plan)
	}
	if got := frozenWorkerConfig(admitted, plan)["tools"]; got != "true" {
		t.Fatalf("frozen tools = %q, want true", got)
	}
	if _, err := a.plannedWorkerRun("do the task", admitted, plan)(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case opts := <-worker.opts:
		if !opts.ToolsEnabled {
			t.Fatal("planned worker ran without tools")
		}
	case <-time.After(time.Second):
		t.Fatal("planned worker did not execute")
	}
}

// localRunWorker records whether its run had a deadline and the budget it was
// held to.
type localRunWorker struct {
	tierToolOptionsWorker
	ran chan localRun
}

type localRun struct {
	deadline bool
	limits   brain.BudgetLimits
}

func (w *localRunWorker) ThinkFull(ctx context.Context, _ string, opts brain.StreamOptions) (string, error) {
	_, has := ctx.Deadline()
	run := localRun{deadline: has}
	if opts.WorkerBudget != nil {
		run.limits = opts.WorkerBudget.Snapshot().Limits
	}
	w.ran <- run
	return "done", nil
}

func TestTieredLocalWorkerRunsWithoutTheSavedTierLimits(t *testing.T) {
	cfg := tierTestConfig()
	cfg.VoiceWorkers.Tiers.Simple.Limits = config.WorkerLimits{RuntimeSeconds: 120, ModelRequests: 10, ToolCalls: 20, TransportRetries: 1}
	jobs := job.NewTable(context.Background())
	defer jobs.Close()
	a := NewAgency(nil, jobs, nil, cfg, nil)
	worker := &localRunWorker{ran: make(chan localRun, 1)}
	a.planFactory = func(context.Context, *config.Config, *config.WorkerPlan) (brain.Provider, error) { return worker, nil }
	_, admitted, plan, err := a.admitWorker(config.WorkerTierSimple)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.plannedWorkerRun("render the clips", admitted, plan)(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case run := <-worker.ran:
		if run.deadline || run.limits.MaxRequests != 0 || run.limits.MaxToolCalls != 0 || run.limits.MaxRuntime != 0 || run.limits.MaxRetries != 1 {
			t.Fatalf("local worker run = %+v, want no deadline or limits and the saved retries", run)
		}
	case <-time.After(time.Second):
		t.Fatal("planned worker did not execute")
	}
}

func TestTieredManagedAdmissionGuardRejectsUntieredTask(t *testing.T) {
	cfg := tierTestConfig()
	scope := work.WorkScope{SessionID: "session", RuntimeEpoch: "runtime", ConversationEpoch: "conversation"}
	coordinator := work.NewCoordinator(scope)
	jobs := job.NewTable(context.Background())
	defer jobs.Close()
	a := NewAgency(nil, jobs, nil, cfg, nil)
	observer := a.managedObserver(coordinator, scope, nil, cfg)
	if err := observer.Admitted("managed-1", "run this"); err == nil {
		t.Fatal("tiered managed admission unexpectedly succeeded")
	}
	if got := coordinator.Snapshot(scope); len(got.Jobs) != 0 {
		t.Fatalf("guard registered managed task: %+v", got.Jobs)
	}
}

// sleepWorker works for a while unless its job is stopped first, and reports
// which happened.
type sleepWorker struct {
	tierToolOptionsWorker
	work time.Duration
	done chan error
}

func (w *sleepWorker) ThinkFull(ctx context.Context, _ string, _ brain.StreamOptions) (string, error) {
	select {
	case <-time.After(w.work):
		w.done <- nil
		return "finished", nil
	case <-ctx.Done():
		w.done <- ctx.Err()
		return "", ctx.Err()
	}
}

// A spawned local tier job outlives the tier's saved runtime, and the job
// budget still stops it when one is set.
func TestTieredLocalSpawnKeepsOnlyTheJobBudget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		budget  time.Duration
		stopped bool
	}{
		{"no job budget", 0, false},
		{"a job budget", 300 * time.Millisecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tierTestConfig()
			cfg.VoiceWorkers.Tiers.Simple.Limits.RuntimeSeconds = 1
			var opts []job.Option
			if tc.budget > 0 {
				opts = append(opts, job.WithBudget(tc.budget))
			}
			jobs := job.NewTable(context.Background(), opts...)
			defer jobs.Close()
			p := &Pipeline{Events: events.NewBus()}
			a := NewAgency(p, jobs, nil, cfg, nil)
			a.Wire()
			worker := &sleepWorker{work: 1500 * time.Millisecond, done: make(chan error, 1)}
			a.planFactory = func(context.Context, *config.Config, *config.WorkerPlan) (brain.Provider, error) { return worker, nil }
			metrics := newTurnMetrics()
			a.HandleRoute(context.Background(), p.newTurnConductor(metrics), metrics, RouteDecision{Kind: RouteSpawn, Tier: config.WorkerTierSimple, Transcript: "render the clips"})
			select {
			case err := <-worker.done:
				if stopped := err != nil; stopped != tc.stopped {
					t.Fatalf("worker ended with %v, want stopped=%v", err, tc.stopped)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the job never ended")
			}
		})
	}
}
