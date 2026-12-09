package brain

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-go-sdk/pkg/obey"
	"github.com/Obedience-Corp/obey-voice/internal/testmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

type fakeObeySessions struct {
	mu      sync.Mutex
	opened  []obey.SessionOptions
	convs   []*fakeObeyConversation
	openErr error
	reply   func(prompt string) (*obey.Result, error)
	// refuseFiles is returned for any turn sent with pictures.
	refuseFiles error
}

func (f *fakeObeySessions) open(_ context.Context, opts obey.SessionOptions) (obeyConversation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.openErr != nil {
		return nil, f.openErr
	}
	c := &fakeObeyConversation{sessions: f, stopped: make(chan struct{})}
	f.opened = append(f.opened, opts)
	f.convs = append(f.convs, c)
	return c, nil
}

type fakeObeyConversation struct {
	sessions *fakeObeySessions
	prompts  []string
	files    [][]string
	stopped  chan struct{}
}

func (c *fakeObeyConversation) send(_ context.Context, prompt string, files []string, emit func(obey.Event) error) (*obey.Result, error) {
	c.prompts = append(c.prompts, prompt)
	c.files = append(c.files, files)
	if len(files) > 0 && c.sessions.refuseFiles != nil {
		return nil, c.sessions.refuseFiles
	}
	if c.sessions.reply != nil {
		return c.sessions.reply(prompt)
	}
	return &obey.Result{Text: "Ada: Sure."}, nil
}

func (c *fakeObeyConversation) stop(context.Context) error { close(c.stopped); return nil }

func obeySessionTestBrain(t *testing.T, sessions *fakeObeySessions) *ObeyBrain {
	b := obeyTestBrain(func(context.Context, string, *obey.RunOptions, func(obey.Event) error) (*obey.Result, error) {
		return &obey.Result{Text: "Ada: One-shot."}, nil
	})
	b.sessions = sessions
	b.cfg.MaxHistory = 10
	return b
}

func TestObeyConversationTurnsShareOneDaemonSession(t *testing.T) {
	sessions := &fakeObeySessions{}
	b := obeySessionTestBrain(t, sessions)
	for _, input := range []string{"first question", "second question"} {
		if _, err := b.ThinkFull(context.Background(), input, StreamOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if len(sessions.convs) != 1 {
		t.Fatalf("sessions opened = %d, want 1", len(sessions.convs))
	}
	prompts := sessions.convs[0].prompts
	if len(prompts) != 2 {
		t.Fatalf("turns sent = %d, want 2", len(prompts))
	}
	if !strings.Contains(prompts[0], "persona instructions") {
		t.Fatalf("seeding prompt lacks the system prompt: %q", prompts[0])
	}
	// The session already has the system prompt and the first exchange.
	if strings.Contains(prompts[1], "persona instructions") || strings.Contains(prompts[1], "first question") {
		t.Fatalf("follow-up prompt repeats what the session has: %q", prompts[1])
	}
	if !strings.Contains(prompts[1], "second question") {
		t.Fatalf("follow-up prompt lacks the input: %q", prompts[1])
	}
	if len(b.History()) != 4 {
		t.Fatalf("history = %d turns, want 4", len(b.History()))
	}
}

func TestObeyAnnouncementIsReplayedIntoTheSession(t *testing.T) {
	sessions := &fakeObeySessions{}
	b := obeySessionTestBrain(t, sessions)
	if _, err := b.ThinkFull(context.Background(), "set a timer", StreamOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := b.AppendAssistantResponse("Your timer is done."); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ThinkFull(context.Background(), "thanks", StreamOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(sessions.convs) != 1 {
		t.Fatalf("sessions opened = %d, want 1", len(sessions.convs))
	}
	if p := sessions.convs[0].prompts[1]; !strings.Contains(p, "Your timer is done.") || strings.Contains(p, "set a timer") {
		t.Fatalf("follow-up prompt = %q, want only the unsent announcement replayed", p)
	}
}

func TestObeyVoiceHistoryChangesReseedTheSession(t *testing.T) {
	for name, change := range map[string]func(*ObeyBrain){
		"clear":   func(b *ObeyBrain) { b.ClearHistory() },
		"compact": func(b *ObeyBrain) { b.ReseedContinuity([]Turn{{Role: "assistant", Content: "summary of before"}}) },
		"persona": func(b *ObeyBrain) { b.systemPrompt = "another persona" },
		"mode":    func(b *ObeyBrain) { b.cfg.ObeyToolPolicy = "autonomous" },
	} {
		t.Run(name, func(t *testing.T) {
			sessions := &fakeObeySessions{}
			b := obeySessionTestBrain(t, sessions)
			opts := StreamOptions{}
			if name == "mode" {
				opts.ToolsEnabled = true
			}
			if _, err := b.ThinkFull(context.Background(), "first", StreamOptions{}); err != nil {
				t.Fatal(err)
			}
			change(b)
			if _, err := b.ThinkFull(context.Background(), "second", opts); err != nil {
				t.Fatal(err)
			}
			if len(sessions.convs) != 2 {
				t.Fatalf("sessions opened = %d, want 2", len(sessions.convs))
			}
			<-sessions.convs[0].stopped
			if p := sessions.convs[1].prompts[0]; !strings.Contains(p, b.systemPrompt) {
				t.Fatalf("new session was not seeded: %q", p)
			}
		})
	}
}

func TestObeyFailedTurnDropsTheSession(t *testing.T) {
	sessions := &fakeObeySessions{}
	b := obeySessionTestBrain(t, sessions)
	sessions.reply = func(string) (*obey.Result, error) { return nil, errors.New("daemon went away") }
	if _, err := b.ThinkFull(context.Background(), "first", StreamOptions{}); err == nil {
		t.Fatal("want error")
	}
	<-sessions.convs[0].stopped
	sessions.reply = nil
	if _, err := b.ThinkFull(context.Background(), "second", StreamOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(sessions.convs) != 2 {
		t.Fatalf("sessions opened = %d, want 2", len(sessions.convs))
	}
}

func TestObeyTransientAndUnsupportedTurnsRunOneShot(t *testing.T) {
	sessions := &fakeObeySessions{}
	b := obeySessionTestBrain(t, sessions)
	if got, err := b.ThinkFull(context.Background(), "side task", StreamOptions{TransientHistory: true}); err != nil || got != "One-shot." {
		t.Fatalf("transient = %q, %v", got, err)
	}
	sessions.openErr = &obey.Error{Code: "unsupported_protocol"}
	if got, err := b.ThinkFull(context.Background(), "hello", StreamOptions{}); err != nil || got != "One-shot." {
		t.Fatalf("unsupported = %q, %v", got, err)
	}
	if len(sessions.opened) != 0 {
		t.Fatalf("sessions opened = %d, want 0", len(sessions.opened))
	}
}

func TestObeySessionSendsEachPictureOnce(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	first := importImage(t, "first.png", testmedia.SolidPNG(40))
	second := importImage(t, "second.png", testmedia.PNG())
	sessions := &fakeObeySessions{}
	b := obeySessionTestBrain(t, sessions)
	for _, turn := range []struct {
		input string
		refs  []chatmedia.Ref
	}{{"what is this?", []chatmedia.Ref{first}}, {"and this?", []chatmedia.Ref{second}}, {"thanks", nil}} {
		if _, err := b.ThinkFull(context.Background(), turn.input, StreamOptions{Attachments: turn.refs}); err != nil {
			t.Fatal(err)
		}
	}
	if len(sessions.convs) != 1 {
		t.Fatalf("sessions opened = %d, want 1", len(sessions.convs))
	}
	got := sessions.convs[0].files
	if len(got) != 3 || len(got[0]) != 1 || len(got[1]) != 1 || len(got[2]) != 0 {
		t.Fatalf("pictures per turn = %v, want one, one, none", got)
	}
}

func TestObeyCloseStopsTheSessionBeforeReturning(t *testing.T) {
	sessions := &fakeObeySessions{}
	b := obeySessionTestBrain(t, sessions)
	if _, err := b.ThinkFull(context.Background(), "hello", StreamOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sessions.convs[0].stopped:
	default:
		t.Fatal("Close returned before the daemon session was stopped")
	}
}

func TestObeySessionRefusingPicturesIsReseededWithout(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	picture := importImage(t, "picture.png", testmedia.PNG())
	sessions := &fakeObeySessions{refuseFiles: errors.New("provider error 7009: CONTEXT_COUNT_UNKNOWN")}
	b := obeySessionTestBrain(t, sessions)
	var withheld int
	opts := StreamOptions{Attachments: []chatmedia.Ref{picture}, OnImagesWithheld: func(string, []chatmedia.Ref) { withheld++ }}
	if _, err := b.ThinkFull(context.Background(), "what is this?", opts); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ThinkFull(context.Background(), "and now?", StreamOptions{Attachments: []chatmedia.Ref{picture}}); err != nil {
		t.Fatal(err)
	}
	if withheld != 1 || len(sessions.convs) != 2 {
		t.Fatalf("withheld=%d sessions=%d, want one notice and a reseeded session", withheld, len(sessions.convs))
	}
	if got := sessions.convs[1].files; len(got) != 2 || len(got[0]) != 0 || len(got[1]) != 0 {
		t.Fatalf("pictures sent to the reseeded session = %v, want none", got)
	}
}

// timerObeyConversation is a daemon session that keeps timers: watch plays
// events and then blocks until the watch ends.
type timerObeyConversation struct {
	*fakeObeyConversation
	events  []obey.Event
	listed  []obey.Timer
	cancels []string
	watches chan uint64
}

func (c *timerObeyConversation) timersSupported() bool { return true }
func (c *timerObeyConversation) watch(ctx context.Context, from uint64, event func(obey.Event)) error {
	c.watches <- from
	for _, ev := range c.events {
		event(ev)
	}
	<-ctx.Done()
	return ctx.Err()
}
func (c *timerObeyConversation) listTimers(context.Context) ([]obey.Timer, error) {
	return c.listed, nil
}
func (c *timerObeyConversation) cancelTimer(_ context.Context, id string) (*obey.Timer, error) {
	c.cancels = append(c.cancels, id)
	return &obey.Timer{TimerID: id, Label: "tea"}, nil
}

type timerObeySessions struct {
	fakeObeySessions
	events []obey.Event
	listed []obey.Timer
	opened chan *timerObeyConversation
}

func (f *timerObeySessions) open(ctx context.Context, opts obey.SessionOptions) (obeyConversation, error) {
	conv, err := f.fakeObeySessions.open(ctx, opts)
	if err != nil {
		return nil, err
	}
	c := &timerObeyConversation{fakeObeyConversation: conv.(*fakeObeyConversation), events: f.events, listed: f.listed, watches: make(chan uint64, 4)}
	f.opened <- c
	return c, nil
}

type recordingTimerSink struct {
	fired   chan RemoteTimerFired
	changed chan []RemoteTimer
}

func newRecordingTimerSink() *recordingTimerSink {
	return &recordingTimerSink{fired: make(chan RemoteTimerFired, 8), changed: make(chan []RemoteTimer, 8)}
}
func (s *recordingTimerSink) RemoteTimerFired(f RemoteTimerFired)    { s.fired <- f }
func (s *recordingTimerSink) RemoteTimersChanged(list []RemoteTimer) { s.changed <- list }

func receiveWithin[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
	var zero T
	return zero
}

func seq(n uint64) *uint64 { return &n }

// Bound to a sink, the brain opens a session for the persona's timer owner
// ahead of any turn and reports the daemon's reminders and timers; the first
// turn seeds that session as a new one, and only the watcher announces.
func TestObeyBrainKeepsASessionForItsTimers(t *testing.T) {
	due := time.Date(2026, 12, 8, 17, 0, 0, 0, time.UTC)
	sessions := &timerObeySessions{opened: make(chan *timerObeyConversation, 4),
		listed: []obey.Timer{{TimerID: "3", Label: "tea", DueAt: due, Length: 10 * time.Minute}},
		events: []obey.Event{
			{Kind: obey.EventTimerFired, DurableSequence: seq(4), TimerFired: &obey.TimerFired{TimerID: "3", Label: "tea", DueAt: due}},
			// A timer with a prompt carries it, for voice to run.
			{Kind: obey.EventTimerFired, DurableSequence: seq(5), TimerFired: &obey.TimerFired{TimerID: "4", Label: "build", DueAt: due, Prompt: "check the build"}},
			// A replay of the same event is not announced again.
			{Kind: obey.EventTimerFired, DurableSequence: seq(4), TimerFired: &obey.TimerFired{TimerID: "3", Label: "tea", DueAt: due}},
		}}
	b := obeySessionTestBrain(t, &sessions.fakeObeySessions)
	b.sessions = sessions
	b.cfg.ObeyCamp = "camp"
	b.timerOwner = obeyTimerOwner("nora")
	b.cfg.ActivePersona = "nora"
	sink := newRecordingTimerSink()
	b.BindTimers(sink)
	conv := receiveWithin(t, sessions.opened, "a session opened for timers")
	if got := sessions.fakeObeySessions.opened[0].TimerOwner; got != "obey-voice:nora" {
		t.Fatalf("timer owner = %q", got)
	}
	if from := receiveWithin(t, conv.watches, "the watcher to attach"); from != 0 {
		t.Fatalf("first attach from %d, want 0 (with backfill)", from)
	}
	if list := receiveWithin(t, sink.changed, "the timer list"); len(list) != 1 || list[0].Label != "tea" || list[0].Length != 10*time.Minute {
		t.Fatalf("timers = %+v", list)
	}
	if fired := receiveWithin(t, sink.fired, "the reminder"); fired.ID != "3" || fired.Label != "tea" || !fired.DueAt.Equal(due) {
		t.Fatalf("fired = %+v", fired)
	}
	if fired := receiveWithin(t, sink.fired, "the prompt timer"); fired.ID != "4" || fired.Prompt != "check the build" || fired.Persona != "nora" {
		t.Fatalf("prompt timer = %+v", fired)
	}
	select {
	case f := <-sink.fired:
		t.Fatalf("reminder announced twice: %+v", f)
	case <-time.After(100 * time.Millisecond):
	}
	// Voice turns have tools on, as the session opened ahead assumed.
	if _, err := b.ThinkFull(context.Background(), "first question", StreamOptions{ToolsEnabled: true}); err != nil {
		t.Fatal(err)
	}
	if n := len(sessions.fakeObeySessions.convs); n != 1 {
		t.Fatalf("sessions opened = %d, want the one opened for timers", n)
	}
	if !strings.Contains(conv.prompts[0], "persona instructions") {
		t.Fatalf("first turn into the early session was not seeded: %q", conv.prompts[0])
	}
	if _, err := b.CancelRemoteTimer(context.Background(), "3"); err != nil || len(conv.cancels) != 1 || conv.cancels[0] != "3" {
		t.Fatalf("cancel = %v %v", conv.cancels, err)
	}
}

// After the session is dropped (a clear), a bound brain opens another so its
// timers still have somewhere to fire; a worker sibling keeps no timers.
func TestObeyBrainReopensItsTimerSessionAfterADrop(t *testing.T) {
	sessions := &timerObeySessions{opened: make(chan *timerObeyConversation, 4)}
	b := obeySessionTestBrain(t, &sessions.fakeObeySessions)
	b.sessions = sessions
	b.cfg.ObeyCamp = "camp"
	b.timerOwner = obeyTimerOwner("nora")
	b.BindTimers(newRecordingTimerSink())
	first := receiveWithin(t, sessions.opened, "the first session")
	receiveWithin(t, first.watches, "the first session's watcher")
	b.ClearHistory()
	receiveWithin(t, first.stopped, "the first session to stop")
	receiveWithin(t, sessions.opened, "a session after the clear")
	if worker := b.Fresh().(*ObeyBrain); worker.timerOwner != "" {
		t.Fatalf("worker keeps timers as %q", worker.timerOwner)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.dropSessionLocked()
	b.mu.Unlock()
	select {
	case <-sessions.opened:
		t.Fatal("session opened after Close")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestBackfilledTimerFiredIsRead(t *testing.T) {
	entry := &obey.TranscriptEntry{ActivityType: "AGENT_TIMER_FIRED", Kind: "timer_fired", Sequence: 7,
		Metadata: []byte(`{"timer_id":"2","label":"stretch","due_at":"2026-12-08T17:00:00Z","late_ms":"90000","prompt":"stand up"}`)}
	fired, ok := backfilledTimerFired(entry)
	if !ok || fired.ID != "2" || fired.Label != "stretch" || fired.Late != 90*time.Second || fired.DueAt.IsZero() || fired.Prompt != "stand up" {
		t.Fatalf("fired = %+v %v", fired, ok)
	}
	if _, ok := backfilledTimerFired(&obey.TranscriptEntry{Kind: "completion"}); ok {
		t.Fatal("completion read as a reminder")
	}
}
