package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/delegation"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/job"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/work"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/workfold"
)

// Agency wires spawn/abort/status routes to the async job table and worker brain.
type Agency struct {
	// speakingSummary counts results being spoken by tryFlushPending.
	speakingSummary atomic.Int32
	pipeline        *Pipeline
	jobs            *job.Table
	worker          brain.Provider
	// retiredWorkers were replaced while jobs ran that may use them; they
	// are closed once no job is running or queued.
	retiredWorkers []brain.Provider
	cfg            *config.Config
	planFactory    func(context.Context, *config.Config, *config.WorkerPlan) (brain.Provider, error)
	// ownFactory builds the persona's own backend for work it does itself.
	ownFactory func(context.Context, *config.Config) (brain.Provider, error)
	// ownJobDefault caps a hosted persona's own job while
	// voice_worker_job_budget is unset.
	ownJobDefault time.Duration
	// cancelExitWait bounds how long a spoken cancel waits for workers to
	// return before it chooses its line.
	cancelExitWait time.Duration
	narrator       *Narrator
	// work folds a job's tool calls into rows: what "what's happening" answers
	// with, and what milestone narration speaks one line of.
	work *workfold.Tracker

	mu      sync.Mutex
	pending []pendingDelivery
	// lastChime is when the timer chime last played.
	lastChime      time.Time
	workerReplies  []workerReply
	workerThreads  map[string][]brain.Turn
	workerOrigins  map[string]workerOrigin
	workerInitErr  error
	workMu         sync.RWMutex
	coordinator    *work.Coordinator
	workScope      work.WorkScope
	workObserver   func(work.Snapshot)
	jobScopes      map[string]work.WorkScope
	managed        map[*delegation.Runtime]struct{}
	managedJobs    map[string]*delegation.Runtime
	managedCurrent *delegation.Runtime
	managedClosing map[*delegation.Runtime]bool
	liveManaged    func() *delegation.Runtime // guarded by mu; provider accessor is concurrency-safe
	personas       map[string]bool            // guarded by mu
	notices        OneTimeNotices             // guarded by mu
	// heldReplies wait for their speech to start or be given up. Until then
	// history may take only the ones the chat already shows, so the saved
	// thread follows the order the user saw and heard.
	heldReplies map[string]workerReply
	// workerThreadRevs is the revision of each saved thread checkpoint.
	workerThreadRevs map[string]uint64 // guarded by mu
	// steers are the spawned jobs a correction can reach. Registration runs
	// under the job table's lock, so it has a mutex of its own.
	steersMu sync.Mutex
	steers   map[string]*jobSteer
	// heldMedia are the images of an answer delivered in place of a failed
	// correction's run, kept apart from that job's saved thread.
	heldMedia map[string][]chatmedia.Ref // guarded by mu
	// sameOutputs holds each job's run of tool rounds with the same output.
	sameOutputs map[string]sameOutputRun // guarded by mu
	// onJobControl observes each job control the host settled, and
	// onControlWork each ControlWork call; tests only.
	onJobControl  func(controlOutcome)
	onControlWork func(WorkActor, WorkRequest)
	// runningFor replaces a job's running time in the facts a turn is given;
	// a measurement sets it, production never does.
	runningFor func(job.Info) time.Duration
	// inlineRefusedShown holds the personas told this session that their
	// inline work is refused.
	inlineRefusedShown map[string]bool // guarded by mu
	// memory holds local Ollama jobs back while their model would not fit.
	memory *localMemory // guarded by mu
}

// NewAgency constructs the spawn coordinator. worker may be nil when construction
// failed; spawn will surface the error at job start.
func NewAgency(p *Pipeline, jobs *job.Table, worker brain.Provider, cfg *config.Config, workerErr error) *Agency {
	a := &Agency{
		pipeline:       p,
		jobs:           jobs,
		worker:         worker,
		cfg:            cloneConfig(cfg),
		planFactory:    brain.NewPlannedWorker,
		ownFactory:     newOwnWorker,
		ownJobDefault:  time.Duration(config.DefaultHostedOwnJobBudget) * time.Second,
		cancelExitWait: cancelExitWait,
		notices:        config.NewNotices(""),
		work:           workfold.New(),
		workerThreads:  make(map[string][]brain.Turn),
		workerOrigins:  make(map[string]workerOrigin),
		workerInitErr:  workerErr,
		jobScopes:      make(map[string]work.WorkScope),
		managed:        make(map[*delegation.Runtime]struct{}),
		managedJobs:    make(map[string]*delegation.Runtime),
		managedClosing: make(map[*delegation.Runtime]bool),
	}
	if jobs != nil && tieredWorkers(cfg) {
		jobs.SetWorkerLimits(cfg.VoiceWorkers.Policy.ConcurrentWorkers, cfg.VoiceWorkers.Policy.QueuedWorkers)
	}
	a.narrator = NewNarrator(a)
	if jobs != nil && cfg != nil {
		jobs.SetEnabled(!cfg.VoiceWorkersDisabled && !cfg.CustomAgent)
	}
	a.notePersonaLocked(a.cfg)
	return a
}

// Wire attaches route handlers and job callbacks to the pipeline.
func (a *Agency) Wire() {
	if a == nil || a.pipeline == nil || a.jobs == nil {
		return
	}
	a.pipeline.Agency = a
	a.bindConversationWorkers(a.pipeline.Brain)
	a.pipeline.JobActive = a.jobs.Active
	a.pipeline.ManagedWorkActive = a.managedActive
	a.jobs.OnDone(a.onJobDone)
	a.jobs.OnExit(a.onJobExited)
	a.jobs.OnQueued(a.onJobQueued)
	a.jobs.OnStart(a.onJobStarted)
	if a.narrator != nil {
		a.narrator.Wire()
	}
}

// HandleRoute executes spawn, job.abort, and job.status routes. OnRoute fires
// exactly once per call, after the handler, for every kind — including
// job.status and a spawn whose job failed to start — so an observer sees one
// decision per routed turn.
func (a *Agency) HandleRoute(ctx context.Context, turn *turnConductor, metrics *turnMetrics, d RouteDecision) {
	if a == nil {
		return
	}
	if work := a.turnWork(ctx); work.inline && a.writesStory(d) {
		a.refuseInlineSpawn(ctx, turn, metrics, d, work)
		if a.pipeline.OnRoute != nil {
			a.pipeline.OnRoute(d)
		}
		return
	}
	if d.Kind != RouteSpawn {
		a.emitRouteDecision(metrics, d, "handled", "", "")
	}
	switch d.Kind {
	case RouteSpawn:
		a.handleSpawn(ctx, turn, metrics, d)
	case RouteNarrate, RouteNarratePause, RouteNarrateResume, RouteNarrateSkip, RouteNarrateStop:
		if a.workEnabled() && d.Kind == RouteNarrate && wantsWrittenStory(d.Transcript, config.WorkDirFrom(a.currentConfig())) {
			a.pipeline.emit(events.Error{Stage: "job", Message: "Story-writing narration is unavailable with the experimental work inbox. Existing files can still be read aloud."})
			return
		}
		if a.narrator != nil {
			a.narrator.HandleRoute(ctx, turn, metrics, d)
		}
	case RouteJobAbort:
		a.handleAbort(ctx, turn, metrics)
	case RouteJobStatus:
		a.speakJobStatus(ctx, turn, metrics)
	case RouteJobControl:
		a.handleJobControl(ctx, turn, metrics)
	}
	if a.pipeline.OnRoute != nil {
		a.pipeline.OnRoute(d)
	}
}

// writesStory reports a narrate route the story writer, a job, would answer.
func (a *Agency) writesStory(d RouteDecision) bool {
	if d.Kind != RouteNarrate {
		return false
	}
	dir := config.WorkDirFrom(a.currentConfig())
	if a.narrator != nil {
		dir = a.narrator.workDir()
	}
	return wantsWrittenStory(d.Transcript, dir)
}

func (a *Agency) workerProvider() (brain.Provider, error) {
	experimental := a.workEnabled()
	a.mu.Lock()
	defer a.mu.Unlock()
	if experimental && providerName(a.cfg) != "ollama" {
		return nil, errors.New("experimental work requires a local worker")
	}
	if a.worker != nil {
		return a.worker, nil
	}
	if a.workerInitErr != nil {
		return nil, a.workerInitErr
	}
	return nil, fmt.Errorf("worker provider is not configured")
}

func (a *Agency) currentConfig() *config.Config {
	a.mu.Lock()
	defer a.mu.Unlock()
	return cloneConfig(a.cfg)
}

func (a *Agency) workerAdmission() (brain.Provider, *config.Config, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	err := a.workerInitErr
	if a.worker == nil && err == nil {
		err = errors.New("worker provider is not configured")
	}
	return a.worker, cloneConfig(a.cfg), err
}

func (a *Agency) AfterTurn() {
	if a == nil {
		return
	}
	if a.narrator != nil {
		a.narrator.tryFlushPending()
	}
	a.tryFlushPending()
}
