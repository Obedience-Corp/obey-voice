package voiceagent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/stt"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// Error cases first, per repo standards.

func TestNewRejectsMissingRequirements(t *testing.T) {
	tests := []struct {
		name string
		opts Options
		want string
	}{
		{"no config", Options{Events: events.NewBus()}, "Config is required"},
		{"no events", Options{Config: &config.Config{}}, "Events is required"},
		{"neither", Options{}, "Config is required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent, cleanup, err := New(context.Background(), tt.opts)
			if err == nil {
				t.Fatal("New succeeded with an incomplete Options")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to mention %q", err, tt.want)
			}
			if agent != nil || cleanup != nil {
				t.Error("a failed New must return no agent and no cleanup to call")
			}
		})
	}
}

// A provider that fails to construct must not leak the resources acquired before
// it. This is what the reverse-order cleanup stack exists for, and the reason
// every error path in New runs it before returning.
func TestNewRunsCleanupWhenAProviderFails(t *testing.T) {
	agent, cleanup, err := New(context.Background(), Options{
		Config:   &config.Config{BrainProvider: "nonexistent-provider-xyz"},
		Events:   events.NewBus(),
		TextOnly: true,
		Silent:   true,
	})
	if err == nil {
		t.Fatalf("New succeeded with an unknown brain provider; agent=%v", agent)
	}
	if cleanup != nil {
		t.Error("a failed New must not hand back a cleanup — it has already run its own")
	}
}

// The embedding contract: every provider can be supplied by the host, and when
// all of them are, New must not touch a microphone, a speaker or a model file.
// If this test ever needs hardware, the surface has stopped being embeddable.
func TestNewUsesInjectedWorker(t *testing.T) {
	worker := &recordingInjectedWorker{reply: "worker-done"}
	started := make(chan struct{}, 1)
	finished := make(chan events.JobFinished, 1)
	bus := events.NewBus()
	events.Subscribe(bus, func(events.JobStarted) {
		select {
		case started <- struct{}{}:
		default:
		}
	})
	events.Subscribe(bus, func(e events.JobFinished) {
		select {
		case finished <- e:
		default:
		}
	})

	agent, cleanup, err := New(context.Background(), Options{
		Config:   &config.Config{AgentName: "Test", VoiceToolsEnabled: true},
		Events:   bus,
		Brain:    &stubBrain{},
		Worker:   worker,
		TextOnly: true,
		Silent:   true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer cleanup()

	if err := agent.SendText(context.Background(), "search the web for rust"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("JobStarted never fired")
	}
	select {
	case got := <-finished:
		if !strings.Contains(got.Summary, "worker-done") {
			t.Fatalf("JobFinished.Summary = %q, want worker-done", got.Summary)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("JobFinished never fired")
	}
	calls, opts := worker.snapshot()
	if calls == 0 {
		t.Fatal("injected worker ThinkFull was not called")
	}
	if !opts.ToolsEnabled || opts.RouterToolsPolicy != brain.RouterToolsLegacy {
		t.Fatalf("worker opts = %+v, want tools on and legacy", opts)
	}
}

func TestNewIgnoresWorkerErrWhenWorkerIsSet(t *testing.T) {
	worker := &recordingInjectedWorker{reply: "ok"}
	agent, cleanup, err := New(context.Background(), Options{
		Config:    &config.Config{AgentName: "Test", VoiceToolsEnabled: true},
		Events:    events.NewBus(),
		Brain:     &stubBrain{},
		Worker:    worker,
		WorkerErr: errInjectedWorker,
		TextOnly:  true,
		Silent:    true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer cleanup()
	if err := agent.SendText(context.Background(), "search the web for rust"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		calls, _ := worker.snapshot()
		if calls > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("injected worker was not used; WorkerErr should have been ignored")
}

// json_route reaches the pipeline as the route_only policy plus the JSON flag;
// single_call as the route_only policy, decided inside the Ollama brain.
func TestNewWiresTheRouterSetting(t *testing.T) {
	for _, tc := range []struct {
		setting string
		policy  brain.RouterToolsPolicy
		json    bool
	}{
		{"", brain.RouterToolsDirect, false},
		{"direct", brain.RouterToolsDirect, false},
		{"route_only", brain.RouterToolsRouteOnly, false},
		{"json_route", brain.RouterToolsRouteOnly, true},
		{"single_call", brain.RouterToolsRouteOnly, false},
		{"legacy", brain.RouterToolsDirect, false},
	} {
		t.Run(tc.setting, func(t *testing.T) {
			agent, cleanup, err := New(context.Background(), Options{
				Config:   &config.Config{AgentName: "Test", VoiceToolsEnabled: true, VoiceRouterTools: tc.setting},
				Events:   events.NewBus(),
				Brain:    &stubBrain{},
				Worker:   &recordingInjectedWorker{reply: "ok"},
				TextOnly: true,
				Silent:   true,
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer cleanup()
			if agent.RouterToolsPolicy != tc.policy || agent.RouteJSON != tc.json {
				t.Fatalf("policy=%q json=%v, want %q %v", agent.RouterToolsPolicy, agent.RouteJSON, tc.policy, tc.json)
			}
		})
	}
}

func TestNewAcceptsFullyInjectedProviders(t *testing.T) {
	bus := events.NewBus()
	fakeBrain := &stubBrain{}
	fakeTTS := &stubTTS{}
	fakePlayer := &stubPlayer{}

	agent, cleanup, err := New(context.Background(), Options{
		Config:   &config.Config{AgentName: "Test", VoiceToolsEnabled: true},
		Events:   bus,
		Brain:    fakeBrain,
		TTS:      fakeTTS,
		Player:   fakePlayer,
		TextOnly: true, // no capture device
	})
	if err != nil {
		t.Fatalf("New with injected providers: %v", err)
	}
	defer cleanup()

	if agent.Pipeline == nil {
		t.Fatal("agent has no pipeline")
	}
	if agent.Brain != brain.Provider(fakeBrain) {
		t.Error("injected Brain was not used")
	}
	if agent.Player != audio.Engine(fakePlayer) {
		t.Error("injected Player was not used")
	}
	if !agent.HasTTS() {
		t.Error("injected TTS was not installed")
	}
	if !agent.VoiceToolsEnabled {
		t.Error("Config.VoiceToolsEnabled did not reach the pipeline")
	}
}

// Silent mode must not construct a player at all, so a host that only wants text
// turns never opens an audio device.
func TestSilentModeBuildsNoPlayer(t *testing.T) {
	agent, cleanup, err := New(context.Background(), Options{
		Config:   &config.Config{AgentName: "Test"},
		Events:   events.NewBus(),
		Brain:    &stubBrain{},
		TextOnly: true,
		Silent:   true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer cleanup()

	if agent.Player != nil {
		t.Error("silent mode built a player")
	}
	if agent.HasTTS() {
		t.Error("silent mode installed a TTS provider")
	}
}

// The cleanup must be safe to call, and calling it must not panic on a partially
// configured agent — hosts defer it immediately after New.
func TestCleanupIsSafeOnAMinimalAgent(t *testing.T) {
	_, cleanup, err := New(context.Background(), Options{
		Config:   &config.Config{AgentName: "Test"},
		Events:   events.NewBus(),
		Brain:    &stubBrain{},
		TextOnly: true,
		Silent:   true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cleanup()
}

// Logf receives non-fatal setup problems rather than them going to stderr
// unconditionally. A nil Logf must be safe.
func TestNilLogfIsSafe(t *testing.T) {
	_, cleanup, err := New(context.Background(), Options{
		Config:   &config.Config{AgentName: "Test"},
		Events:   events.NewBus(),
		Brain:    &stubBrain{},
		TextOnly: true,
		Silent:   true,
		Logf:     nil,
	})
	if err != nil {
		t.Fatalf("New with nil Logf: %v", err)
	}
	cleanup()
}

// --- stubs -----------------------------------------------------------------

var errInjectedWorker = errors.New("stale worker construction error")

type recordingInjectedWorker struct {
	mu       sync.Mutex
	calls    int
	lastOpts brain.StreamOptions
	reply    string
}

func (w *recordingInjectedWorker) ThinkStream(ctx context.Context, input string, opts brain.StreamOptions) (*brain.Stream, error) {
	return (&stubBrain{}).ThinkStream(ctx, input, opts)
}

func (w *recordingInjectedWorker) ThinkFull(_ context.Context, _ string, opts brain.StreamOptions) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls++
	w.lastOpts = opts
	return w.reply, nil
}

func (w *recordingInjectedWorker) snapshot() (int, brain.StreamOptions) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.calls, w.lastOpts
}

func (*recordingInjectedWorker) ClearHistory() {}
func (*recordingInjectedWorker) History() []brain.Turn {
	return nil
}
func (*recordingInjectedWorker) LoadHistory([]brain.Turn) {}

type stubBrain struct{ history []brain.Turn }

func (s *stubBrain) ThinkStream(ctx context.Context, _ string, _ brain.StreamOptions) (*brain.Stream, error) {
	chunks := make(chan string)
	done := make(chan brain.StreamResult, 1)
	close(chunks)
	done <- brain.StreamResult{}
	close(done)
	return &brain.Stream{Chunks: chunks, Done: done}, nil
}
func (s *stubBrain) ThinkFull(context.Context, string, brain.StreamOptions) (string, error) {
	return "ok", nil
}
func (s *stubBrain) ClearHistory()                  { s.history = nil }
func (s *stubBrain) History() []brain.Turn          { return s.history }
func (s *stubBrain) LoadHistory(turns []brain.Turn) { s.history = turns }

type stubTTS struct{}

func (s *stubTTS) Synthesize(ctx context.Context, text string) (*audio.PCMStream, error) {
	stream := audio.NewPCMStream(ctx)
	stream.Close()
	return stream, nil
}
func (s *stubTTS) Available() bool                       { return true }
func (s *stubTTS) ListVoices(string, string) []tts.Voice { return nil }

type stubPlayer struct{}

func (s *stubPlayer) PlayStream(context.Context, *audio.PCMStream) (*audio.Playback, error) {
	return nil, nil
}
func (s *stubPlayer) Stop()           {}
func (s *stubPlayer) IsPlaying() bool { return false }
func (s *stubPlayer) Close() error    { return nil }

type stubCapture struct{}

func (*stubCapture) Subscribe(int) (int, <-chan []float32) { return 0, make(chan []float32) }
func (*stubCapture) Unsubscribe(int)                       {}
func (*stubCapture) Reset()                                {}

type stubSTT struct{}

func (*stubSTT) Start(context.Context) (stt.Session, error) { return nil, nil }
func (*stubSTT) Available() bool                            { return true }

// --- event stream ----------------------------------------------------------

// The bus is synchronous: its handlers run inline on the pipeline's goroutine.
// A slow consumer must therefore lose events rather than stall speech, and must
// be able to tell that it did.
func TestEventStreamDropsRatherThanBlocking(t *testing.T) {
	agent, cleanup := textAgent(t)
	defer cleanup()

	const buffer = 4
	stream := agent.EventStream(buffer)
	defer stream.Close()

	// Emit well past the buffer without reading a single event. If the adapter
	// blocked, this would deadlock and the test would time out.
	const emitted = 50
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range emitted {
			agent.Pipeline.Events.Emit(events.Error{Stage: "test", Message: "x"})
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("publishing blocked — a full EventStream must drop, not stall the pipeline")
	}

	if got := stream.Dropped(); got == 0 {
		t.Error("Dropped() = 0 after overflowing the buffer; a silent drop policy is " +
			"indistinguishable from a bug")
	}
	if got := len(stream.C()); got > buffer {
		t.Errorf("buffered %d events, want at most %d", got, buffer)
	}
}

func TestEventStreamDeliversWhenKeepingUp(t *testing.T) {
	agent, cleanup := textAgent(t)
	defer cleanup()

	stream := agent.EventStream(16)
	defer stream.Close()

	agent.Pipeline.Events.Emit(events.Error{Stage: "test", Message: "hello"})
	select {
	case e := <-stream.C():
		if got, ok := e.(events.Error); !ok || got.Message != "hello" {
			t.Errorf("received %#v, want the published Error event", e)
		}
	case <-time.After(time.Second):
		t.Fatal("published event never arrived")
	}
	if got := stream.Dropped(); got != 0 {
		t.Errorf("Dropped() = %d with a consumer keeping up, want 0", got)
	}
}

// Close must unsubscribe. A stream that keeps receiving after Close would panic
// on send-to-closed-channel the moment the next event fires.
func TestEventStreamCloseUnsubscribes(t *testing.T) {
	agent, cleanup := textAgent(t)
	defer cleanup()

	stream := agent.EventStream(8)
	stream.Close()
	stream.Close() // must be idempotent

	// Publishing after Close must not panic.
	agent.Pipeline.Events.Emit(events.Error{Stage: "test", Message: "after close"})

	if _, open := <-stream.C(); open {
		t.Error("channel should be closed and drained after Close")
	}
}

// A zero or negative buffer must not produce an unbuffered channel, which would
// drop everything except perfectly-timed reads.
func TestEventStreamRejectsUnbufferedRequest(t *testing.T) {
	agent, cleanup := textAgent(t)
	defer cleanup()

	for _, buffer := range []int{0, -1} {
		stream := agent.EventStream(buffer)
		if cap(stream.C()) == 0 {
			t.Errorf("EventStream(%d) produced an unbuffered channel", buffer)
		}
		stream.Close()
	}
}

// --- interrupt -------------------------------------------------------------

// Both are ordinary host states, not errors: a hotkey pressed before anything is
// running, and a hotkey pressed twice.
func TestInterruptIsSafeWithNoTurnAndWhenRepeated(t *testing.T) {
	agent, cleanup := textAgent(t)
	defer cleanup()

	agent.Interrupt()
	agent.Interrupt()
}

func TestSendTextClearsOnlyItsOwnCancel(t *testing.T) {
	agent, cleanup := textAgent(t)
	defer cleanup()

	if err := agent.SendText(context.Background(), "first"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	// After a completed turn there is nothing in flight, so Interrupt is a no-op
	// rather than a panic or a stale cancel firing into the next turn.
	agent.Interrupt()

	if err := agent.SendText(context.Background(), "second"); err != nil {
		t.Fatalf("second SendText: %v", err)
	}
}

func textAgent(t *testing.T) (*Agent, func()) {
	t.Helper()
	agent, cleanup, err := New(context.Background(), Options{
		Config:   &config.Config{AgentName: "Test"},
		Events:   events.NewBus(),
		Brain:    &stubBrain{},
		TextOnly: true,
		Silent:   true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return agent, cleanup
}

// A field that is accepted and then ignored is worse than an absent one. These
// pin that the two stage-2 options actually reach the thing they configure.
// Env and PromptsDir only reach a brain New builds from Config. With an
// injected Brain they would be silently ignored, so New must refuse them —
// a constructor that accepts an option and discards it is how this library's
// earliest bugs looked.
func TestNewRejectsDeadOptionsWithInjectedBrain(t *testing.T) {
	tests := []struct {
		name string
		opts Options
		want string
	}{
		{
			"env with injected brain",
			Options{
				Config: &config.Config{AgentName: "Test"},
				Events: events.NewBus(), Brain: &stubBrain{},
				TextOnly: true, Silent: true,
				Env: brain.Env{User: "svc"},
			},
			"Options.Env",
		},
		{
			"prompts dir with injected brain",
			Options{
				Config: &config.Config{AgentName: "Test"},
				Events: events.NewBus(), Brain: &stubBrain{},
				TextOnly: true, Silent: true,
				PromptsDir: "/tmp/some-embedder-prompts",
			},
			"Options.PromptsDir",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent, cleanup, err := New(context.Background(), tt.opts)
			if err == nil {
				t.Fatal("New accepted an option an injected Brain can never see")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to mention %q", err, tt.want)
			}
			if agent != nil || cleanup != nil {
				t.Error("a failed New must return no agent and no cleanup to call")
			}
		})
	}
}

func TestOptionsEnvReachesBrainConstructedByNew(t *testing.T) {
	var systemPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_, _ = io.WriteString(w, `{"models":[{"name":"test-model"},{"name":"host-only-model"}]}`)
		case "/api/chat":
			body, _ := io.ReadAll(r.Body)
			systemPrompt = string(body)
			_, _ = io.WriteString(w, `{"model":"test-model","message":{"role":"assistant","content":"ok"},"done":true}`+"\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	cfg := &config.Config{
		AgentName:                 "Test",
		BrainProvider:             "ollama",
		OllamaModel:               "test-model",
		OllamaHost:                srv.URL,
		EnvironmentContextEnabled: true,
	}
	agent, cleanup, err := New(context.Background(), Options{
		Config: cfg, Events: events.NewBus(), TextOnly: true, Silent: true,
		Env:        brain.Env{User: "svc-account", Hostname: "prod-1", OS: "linux/amd64"},
		PromptsDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer cleanup()
	if err := agent.SendText(context.Background(), "hello"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	for _, want := range []string{"User: svc-account", "Hostname: prod-1", "OS: linux/amd64"} {
		if !strings.Contains(systemPrompt, want) {
			t.Errorf("Options.Env did not reach New's brain: want %q in request %s", want, systemPrompt)
		}
	}
	// A supplied Env that leaves Models unset lists none: the host's
	// inventory must not reach a prompt the embedder is answering for.
	if strings.Contains(systemPrompt, "host-only-model") {
		t.Errorf("a supplied Env leaked the host's installed models: %s", systemPrompt)
	}
	if cfg.RuntimeEnvUser != "" || cfg.RuntimeEnvHostname != "" || cfg.RuntimeEnvOS != "" || cfg.RuntimeEnvSupplied {
		t.Fatal("New mutated the caller's config with runtime environment values")
	}
	// The caller's config must not be rewritten underneath it: a host reusing
	// one *Config across agents would otherwise find it mutated.
	if cfg.PromptsDir != "" {
		t.Errorf("New mutated the caller's Config.PromptsDir to %q", cfg.PromptsDir)
	}
}

// installedModelsPrompt runs one text turn through a brain New builds against
// a fake Ollama that has two models installed, and returns the chat request.
func installedModelsPrompt(t *testing.T, env brain.Env) string {
	t.Helper()
	var request string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_, _ = io.WriteString(w, `{"models":[{"name":"test-model","capabilities":["completion"]},{"name":"host-only-model","capabilities":["completion"]}]}`)
		case "/api/chat":
			body, _ := io.ReadAll(r.Body)
			request = string(body)
			_, _ = io.WriteString(w, `{"model":"test-model","message":{"role":"assistant","content":"ok"},"done":true}`+"\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	cfg := &config.Config{AgentName: "Test", BrainProvider: "ollama", OllamaModel: "test-model", OllamaHost: srv.URL, EnvironmentContextEnabled: true}
	agent, cleanup, err := New(context.Background(), Options{Config: cfg, Events: events.NewBus(), TextOnly: true, Silent: true, Env: env, PromptsDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer cleanup()
	if err := agent.SendText(context.Background(), "hello"); err != nil {
		t.Fatalf("SendText: %v", err)
	}
	return request
}

func TestInstalledModelsReachPromptOnlyFromTheHostOrTheEmbedder(t *testing.T) {
	if got := installedModelsPrompt(t, brain.Env{}); !strings.Contains(got, "Installed local models: host-only-model, test-model") {
		t.Errorf("without an Env the brain's own installed list is missing: %s", got)
	}
	got := installedModelsPrompt(t, brain.Env{User: "svc", Models: []string{"served-model"}, OmitBrain: true})
	if !strings.Contains(got, "Installed local models: served-model") || strings.Contains(got, "host-only-model") {
		t.Errorf("a supplied Env must list its own models and never the host's: %s", got)
	}
	if strings.Contains(got, "Running on:") {
		t.Errorf("OmitBrain still named the brain: %s", got)
	}
}

func TestNewRejectsWebRTCFrontendWithoutTheApmBuild(t *testing.T) {
	if config.WebRTCFrontendBuildAvailable() {
		// Built with -tags apm: webrtc construction would succeed here and New
		// would proceed to open a real capture device (opts.Capture is nil on
		// purpose, to reach that code) — exactly what every other New test
		// avoids. The rejection this test checks only exists in a build
		// without the tag.
		t.Skip("apm tag present: webrtc construction would succeed and open real capture hardware")
	}
	// D5 requires a hard, explained rejection here (never a silent fallback to
	// nlms). New must fail before it would otherwise open a real capture
	// device.
	_, _, err := New(context.Background(), Options{
		Config: &config.Config{AgentName: "Test", VoiceFrontend: config.VoiceFrontendWebRTC},
		Events: events.NewBus(), Brain: &stubBrain{}, Silent: true,
	})
	if err == nil {
		t.Fatal("New succeeded with voice_frontend=webrtc in an untagged build")
	}
	if !strings.Contains(err.Error(), "apm tag") {
		t.Errorf("error = %v, want it to explain the missing apm tag", err)
	}
}

func TestOptionsCaptureIsInstalledWithoutOpeningLocalDevice(t *testing.T) {
	capture := &stubCapture{}
	agent, cleanup, err := New(context.Background(), Options{
		Config: &config.Config{AgentName: "Test", VoiceFrontend: config.VoiceFrontendNLMS},
		Events: events.NewBus(), Brain: &stubBrain{}, Silent: true,
		Capture: capture, STT: &stubSTT{},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer cleanup()
	if agent.Capture != capture {
		t.Fatal("Options.Capture was ignored")
	}
}

func TestNewPreservesEnrolledOnlyWithoutLiveAnalyzer(t *testing.T) {
	for _, policy := range []string{config.BargeInSpeakersAnyone, config.BargeInSpeakersEnrolledOnly} {
		t.Run(policy, func(t *testing.T) {
			agent, cleanup, err := New(t.Context(), Options{
				Config: &config.Config{AgentName: "Test", BargeInSpeakers: policy},
				Events: events.NewBus(), Brain: &stubBrain{}, TextOnly: true, Silent: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			verdict := agent.BargeInSpeakerVerdict
			if policy == config.BargeInSpeakersAnyone {
				if verdict != nil {
					t.Fatal("anyone unexpectedly requires recognition")
				}
				return
			}
			if verdict == nil {
				t.Fatal("enrolled_only silently downgraded to anyone")
			}
			if v := verdict(); v.Healthy || v.HasVerdict || v.Enrolled {
				t.Fatalf("missing analyzer reported recognition: %+v", v)
			}
		})
	}
}

type turnPolicyRecorder struct {
	stubBrain
	turn   brain.StreamOptions
	warmed chan brain.StreamOptions
}

func (b *turnPolicyRecorder) ThinkStream(ctx context.Context, input string, opts brain.StreamOptions) (*brain.Stream, error) {
	b.turn = opts
	return b.stubBrain.ThinkStream(ctx, input, opts)
}

func (b *turnPolicyRecorder) WarmupTurn(_ context.Context, opts brain.StreamOptions) {
	b.warmed <- opts
}

func TestNewTieredAgentAppliesCurrentModeToWarmupAndTurn(t *testing.T) {
	workers := config.DefaultVoiceWorkers()
	workers.Mode = config.WorkerModeTiered
	host := "http://127.0.0.1:11434"
	workers.Tiers.Simple.Enabled = true
	workers.Tiers.Simple.Assignment = &config.WorkerAssignment{Provider: "ollama", Model: "fixture", Billing: config.WorkerBillingLocal, EndpointRef: &host}
	b := &turnPolicyRecorder{warmed: make(chan brain.StreamOptions, 1)}
	agent, closeAgent, err := New(t.Context(), Options{
		Config: &config.Config{AgentName: "Test", VoiceToolsEnabled: true, VoiceWorkers: workers},
		Events: events.NewBus(), Brain: b, Silent: true, TextOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer closeAgent()
	// Tiered mode keeps the direct router: the persona hands work to a tier
	// itself. Only the tiers on offer tell the two modes apart.
	for _, tiered := range []bool{true, false} {
		if !tiered {
			settings := agent.Agency.WorkerSettings()
			settings.Revision++
			settings.Mode = config.WorkerModeLegacy
			if err := agent.Agency.ApplyWorkerSettings(settings); err != nil {
				t.Fatal(err)
			}
		}
		agent.StartWarmup(t.Context())
		var warm brain.StreamOptions
		select {
		case warm = <-b.warmed:
		case <-time.After(2 * time.Second):
			t.Fatal("warmup did not reach provider")
		}
		if err := agent.SendText(t.Context(), "Hello there."); err != nil {
			t.Fatal(err)
		}
		for _, opts := range []brain.StreamOptions{warm, b.turn} {
			if !opts.ToolsEnabled || opts.RouterToolsPolicy != brain.RouterToolsDirect || (opts.WorkerTiers != nil) != tiered {
				t.Fatalf("tiered %t, got options %+v", tiered, opts)
			}
			if opts.WorkerTiers != nil && !opts.WorkerTiers.Simple {
				t.Fatal("configured simple worker was missing from route options")
			}
		}
	}
}
