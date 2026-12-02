package brain

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/pi-go-sdk/pkg/pi"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// piStreamScript is one scripted StreamPrompt call: the events it emits and an
// optional terminal error (mirroring the SDK's event/error channel pair).
type piStreamScript struct {
	events []pi.Event
	err    error
}

// fakePiClient scripts stream/blocking turns and records the prompts and
// options each attempt used, mirroring fakeGrokClient.
type fakePiClient struct {
	streamScripts []piStreamScript
	fullResults   []*pi.Result
	fullErrs      []error

	streamPrompts []string
	streamOpts    []*pi.RunOptions
	runPrompts    []string
	runOpts       []*pi.RunOptions
}

var _ piRunner = (*fakePiClient)(nil)

func (f *fakePiClient) StreamPrompt(_ context.Context, prompt string, opts *pi.RunOptions) (<-chan pi.Event, <-chan error) {
	f.streamPrompts = append(f.streamPrompts, prompt)
	f.streamOpts = append(f.streamOpts, opts)

	script := piStreamScript{}
	if len(f.streamScripts) > 0 {
		script = f.streamScripts[0]
		f.streamScripts = f.streamScripts[1:]
	}

	events := make(chan pi.Event, len(script.events))
	errs := make(chan error, 1)
	for _, ev := range script.events {
		events <- ev
	}
	if script.err != nil {
		errs <- script.err
	}
	close(events)
	close(errs)
	return events, errs
}

func (f *fakePiClient) RunPromptCtx(_ context.Context, prompt string, opts *pi.RunOptions) (*pi.Result, error) {
	f.runPrompts = append(f.runPrompts, prompt)
	f.runOpts = append(f.runOpts, opts)

	i := len(f.runPrompts) - 1
	if i < len(f.fullErrs) && f.fullErrs[i] != nil {
		return nil, f.fullErrs[i]
	}
	if i < len(f.fullResults) {
		return f.fullResults[i], nil
	}
	return &pi.Result{Text: "ok"}, nil
}

func newTestPiBrain(c piRunner) *PiBrain {
	return &PiBrain{
		client:          c,
		cfg:             &config.Config{AgentName: "Samantha", MaxHistory: 10},
		systemPrompt:    "SYSTEM",
		turnInstruction: "Reply now.",
	}
}

func piSessionHeader(id string) pi.Event { return &pi.SessionHeader{ID: id} }

func piTextDelta(text string) pi.Event {
	return &pi.MessageUpdate{AssistantMessageEvent: &pi.AssistantMessageEvent{Type: "text_delta", Delta: text}}
}

func piReasoningDelta(text string) pi.Event {
	return &pi.MessageUpdate{AssistantMessageEvent: &pi.AssistantMessageEvent{Type: "thinking_delta", Delta: text}}
}

func mustPiStream(t *testing.T, p *PiBrain, input string) *Stream {
	t.Helper()
	s, err := p.ThinkStream(context.Background(), input, StreamOptions{})
	if err != nil {
		t.Fatalf("ThinkStream(%q) error = %v", input, err)
	}
	return s
}

func TestPiStreamCapturesSessionAndResumes(t *testing.T) {
	fake := &fakePiClient{
		streamScripts: []piStreamScript{
			{events: []pi.Event{piSessionHeader("psess-1"), piTextDelta("One.")}},
			{events: []pi.Event{piSessionHeader("psess-1"), piTextDelta("Two.")}},
		},
	}
	p := newTestPiBrain(fake)

	collectStream(t, mustPiStream(t, p, "first"))
	collectStream(t, mustPiStream(t, p, "second"))

	if got := fake.streamOpts[0].SessionID; got != "" {
		t.Fatalf("turn 1 SessionID = %q, want empty on the first turn", got)
	}
	if got := fake.streamOpts[1].SessionID; got != "psess-1" {
		t.Fatalf("turn 2 SessionID = %q, want psess-1", got)
	}
	// With a live session the prompt must carry only the new turn.
	if prompt := fake.streamPrompts[1]; strings.Contains(prompt, "Recent conversation:") || !strings.Contains(prompt, "User: second") {
		t.Fatalf("turn 2 prompt must be new-text-only:\n%s", prompt)
	}
}

func TestPiStreamFlattensOnlyWithoutSession(t *testing.T) {
	fake := &fakePiClient{
		streamScripts: []piStreamScript{
			// No session id ever arrives: every turn stays on the flatten path.
			{events: []pi.Event{piTextDelta("One.")}},
			{events: []pi.Event{piTextDelta("Two.")}},
		},
	}
	p := newTestPiBrain(fake)

	collectStream(t, mustPiStream(t, p, "first"))
	collectStream(t, mustPiStream(t, p, "second"))

	if prompt := fake.streamPrompts[1]; !strings.Contains(prompt, "Recent conversation:") {
		t.Fatalf("turn 2 without a session must flatten history:\n%s", prompt)
	}
}

func TestPiStreamRetriesOnceWithoutSessionOnRejectedResume(t *testing.T) {
	fake := &fakePiClient{
		streamScripts: []piStreamScript{
			{events: []pi.Event{piSessionHeader("psess-1"), piTextDelta("One.")}},
			// Resumed turn dies before any text (stale session file).
			{err: errors.New("session not found")},
			// Retry without the id succeeds and captures a fresh session.
			{events: []pi.Event{piSessionHeader("psess-2"), piTextDelta("Two.")}},
		},
	}
	p := newTestPiBrain(fake)

	collectStream(t, mustPiStream(t, p, "first"))
	if _, res := collectStream(t, mustPiStream(t, p, "second")); res.Err != nil {
		t.Fatalf("turn 2 should recover via retry, got %v", res.Err)
	}

	if got := fake.streamOpts[1].SessionID; got != "psess-1" {
		t.Fatalf("attempt 2 SessionID = %q, want psess-1", got)
	}
	if got := fake.streamOpts[2].SessionID; got != "" {
		t.Fatalf("retry SessionID = %q, want empty after dropping the session", got)
	}
	if prompt := fake.streamPrompts[2]; !strings.Contains(prompt, "Recent conversation:") {
		t.Fatalf("retry must re-flatten history:\n%s", prompt)
	}
	if p.sessionID != "psess-2" {
		t.Fatalf("sessionID = %q, want the fresh session captured on retry", p.sessionID)
	}
}

func TestPiStreamSkipsReasoningDeltas(t *testing.T) {
	fake := &fakePiClient{
		streamScripts: []piStreamScript{
			{events: []pi.Event{piSessionHeader("psess-1"), piReasoningDelta("I should think..."), piTextDelta("Hello.")}},
		},
	}
	p := newTestPiBrain(fake)

	text, res := collectStream(t, mustPiStream(t, p, "hi"))
	if res.Err != nil {
		t.Fatalf("stream result error = %v", res.Err)
	}
	if text != "Hello." {
		t.Fatalf("text = %q, want only the spoken delta", text)
	}
}

func TestPiStreamErrorStopReasonTriggersRetry(t *testing.T) {
	fake := &fakePiClient{
		streamScripts: []piStreamScript{
			{events: []pi.Event{piSessionHeader("psess-1"), piTextDelta("One.")}},
			// Exit-0 failure shape: an assistant message ending with a terminal
			// stop reason and no text.
			{events: []pi.Event{piSessionHeader("psess-1"), &pi.MessageEnd{Message: &pi.Message{Role: "assistant", StopReason: "error"}}}},
			{events: []pi.Event{piSessionHeader("psess-2"), piTextDelta("Two.")}},
		},
	}
	p := newTestPiBrain(fake)

	collectStream(t, mustPiStream(t, p, "first"))
	if _, res := collectStream(t, mustPiStream(t, p, "second")); res.Err != nil {
		t.Fatalf("turn 2 should recover via retry, got %v", res.Err)
	}
	if got := fake.streamOpts[2].SessionID; got != "" {
		t.Fatalf("retry SessionID = %q, want empty", got)
	}
}

func TestPiThinkFullCapturesSessionAndRetries(t *testing.T) {
	fake := &fakePiClient{
		fullResults: []*pi.Result{
			{Text: "One.", SessionID: "psess-1"},
			nil, // attempt A errors
			{Text: "Two.", SessionID: "psess-2"},
		},
		fullErrs: []error{nil, errors.New("session not found"), nil},
	}
	p := newTestPiBrain(fake)

	if _, err := p.ThinkFull(context.Background(), "first", StreamOptions{}); err != nil {
		t.Fatalf("turn 1 error = %v", err)
	}
	if p.sessionID != "psess-1" {
		t.Fatalf("sessionID = %q, want psess-1 captured", p.sessionID)
	}

	if _, err := p.ThinkFull(context.Background(), "second", StreamOptions{}); err != nil {
		t.Fatalf("turn 2 should recover via retry, got %v", err)
	}
	if got := fake.runOpts[1].SessionID; got != "psess-1" {
		t.Fatalf("attempt 2 SessionID = %q, want psess-1", got)
	}
	if got := fake.runOpts[2].SessionID; got != "" {
		t.Fatalf("retry SessionID = %q, want empty", got)
	}
	if p.sessionID != "psess-2" {
		t.Fatalf("sessionID = %q, want psess-2 after retry", p.sessionID)
	}
	// A resumed blocking turn sends only the new text, no flatten.
	if prompt := fake.runPrompts[1]; strings.Contains(prompt, "Recent conversation:") || !strings.Contains(prompt, "User: second") {
		t.Fatalf("resumed blocking prompt must be new-text-only:\n%s", prompt)
	}
}

func TestPiThinkFullReportsUsage(t *testing.T) {
	fake := &fakePiClient{
		fullResults: []*pi.Result{
			{Text: "ok", Usage: &pi.Usage{Input: 10, Output: 5, Cost: &pi.UsageCost{Total: 0.002}}},
		},
	}
	p := newTestPiBrain(fake)

	var prefill, gen int
	var charge *int64
	if _, err := p.ThinkFull(context.Background(), "hi", StreamOptions{
		OnUsage:       func(in, out int) { prefill, gen = in, out },
		OnWorkerUsage: func(u WorkerUsage) { charge = u.ChargeMicroUSD },
	}); err != nil {
		t.Fatalf("ThinkFull error = %v", err)
	}
	if prefill != 10 || gen != 5 {
		t.Fatalf("usage = (%d, %d), want (10, 5)", prefill, gen)
	}
	if charge == nil || *charge != 2000 {
		t.Fatalf("charge = %v, want 2000 micro-USD", charge)
	}
}

func TestPiRunOptionsGateToolsAndTrust(t *testing.T) {
	p := newTestPiBrain(&fakePiClient{})

	on := p.runOptions(true)
	if !on.Approve || on.NoApprove || on.NoTools {
		t.Fatalf("tools-on options = %+v, want Approve and neither NoApprove nor NoTools", on)
	}

	off := p.runOptions(false)
	if !off.NoTools || !off.NoApprove || off.Approve {
		t.Fatalf("tools-off options = %+v, want NoTools and NoApprove", off)
	}
}

func TestPiBatchTransform(t *testing.T) {
	fake := &fakePiClient{fullResults: []*pi.Result{{Text: "  transformed  "}}}
	b := &piBatch{runner: fake, model: "test-model"}

	res, err := b.Transform(context.Background(), BatchRequest{SystemPrompt: "sys", Text: "hello"})
	if err != nil {
		t.Fatalf("Transform error = %v", err)
	}
	if res.Provider != "pi" || res.Model != "test-model" || res.Text != "transformed" {
		t.Fatalf("result = %+v, want pi/test-model/transformed", res)
	}
	if len(fake.runOpts) != 1 {
		t.Fatalf("runOpts = %d, want 1", len(fake.runOpts))
	}
	opts := fake.runOpts[0]
	if !opts.NoSession || !opts.NoTools || !opts.NoApprove || opts.AppendSystemPrompt != "sys" || opts.Model != "test-model" {
		t.Fatalf("batch options = %+v, want ephemeral, tools-off, untrusted, caller system prompt and model", opts)
	}
	if !strings.Contains(fake.runPrompts[0], "hello") || strings.Contains(fake.runPrompts[0], "sys") {
		t.Fatalf("batch prompt must carry the body, not the system prompt:\n%s", fake.runPrompts[0])
	}
}

func TestPiBatchEmptyResponseIsAnError(t *testing.T) {
	b := &piBatch{runner: &fakePiClient{fullResults: []*pi.Result{{Text: "   "}}}}
	if _, err := b.Transform(context.Background(), BatchRequest{Text: "hello"}); err == nil {
		t.Fatal("Transform with an empty response should fail")
	}
}

func TestNewPiReportsMissingCLI(t *testing.T) {
	t.Setenv("PI_BIN", filepath.Join(t.TempDir(), "missing-pi"))
	t.Setenv("OBEY_PI_BIN", "")

	if _, err := NewPi(&config.Config{AgentName: "Samantha"}); err == nil || !strings.Contains(err.Error(), "pi CLI not found") {
		t.Fatalf("NewPi error = %v, want a pi CLI not found error", err)
	}
}

func TestPiDropsSessionOnClearAndLoadHistory(t *testing.T) {
	p := newTestPiBrain(&fakePiClient{})
	p.sessionID = "psess-1"

	p.ClearHistory()
	if p.sessionID != "" {
		t.Fatalf("ClearHistory: sessionID = %q, want empty", p.sessionID)
	}

	p.sessionID = "psess-2"
	p.LoadHistory([]Turn{{Role: "user", Content: "hi"}})
	if p.sessionID != "" {
		t.Fatalf("LoadHistory: sessionID = %q, want empty", p.sessionID)
	}
	if len(p.history) != 1 {
		t.Fatalf("LoadHistory history len = %d, want 1", len(p.history))
	}
}

func TestPiSessionInfoReportsLiveSession(t *testing.T) {
	p := newTestPiBrain(&fakePiClient{})
	p.sessionID = "psess-12345678"
	p.history = []Turn{{Role: "user", Content: "hi"}}

	want := SessionState{Kind: SessionKindHarness, ID: "psess-12345678", Turns: 1}
	if got := p.SessionInfo(); got != want {
		t.Fatalf("SessionInfo() = %+v, want %+v", got, want)
	}
}
