package brain

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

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
