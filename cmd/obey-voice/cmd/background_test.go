//go:build !integration

package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/presence"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// A model that is missing at login must not leave an assistant that is
// silently not there: it says why, tries again, and carries on once it can.
func TestTheBackgroundAssistantKeepsTryingToStartAndSaysWhy(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	retryStartAfter, retryStartMax = time.Millisecond, 2*time.Millisecond
	t.Cleanup(func() { retryStartAfter, retryStartMax = 5*time.Second, time.Minute })
	slug := config.CurrentProduct().Slug

	var notes []string
	var out bytes.Buffer
	tries := 0
	ended := errors.New("the conversation ended")
	err := runBackground(context.Background(), func() error {
		tries++
		if tries < 3 {
			if doing, live := backgroundDoing(slug); tries == 2 && (!live || doing.Phase != presence.Unavailable || !strings.Contains(doing.Detail, "not found")) {
				t.Errorf("status between tries: live %v, %+v, want unavailable with the reason", live, doing)
			}
			return &startError{errors.New(`model "mimo" not found in ollama`)}
		}
		return ended
	}, func(title, body string) { notes = append(notes, title+": "+body) }, &out)

	if !errors.Is(err, ended) {
		t.Fatalf("got %v, want what ended the conversation", err)
	}
	if tries != 3 {
		t.Fatalf("%d tries, want 3", tries)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "cannot start") {
		t.Fatalf("notifications %q, want one for the one reason", notes)
	}
	if !strings.Contains(out.String(), "Trying again") {
		t.Fatalf("output %q does not say it is trying again", out.String())
	}
	if _, live := backgroundDoing(slug); live {
		t.Fatal("state was left behind after the assistant ended")
	}
	if backgroundPresence != nil {
		t.Fatal("the tracker outlived the assistant")
	}
}

func TestStatusDescribesWhatTheAssistantIsDoing(t *testing.T) {
	now := time.Date(2026, 12, 3, 0, 40, 0, 0, time.UTC)
	var out bytes.Buffer
	describeBackground(&out, presence.State{
		Phase: presence.Asleep, Since: now.Add(-9 * time.Minute),
		Jobs: []presence.Job{{ID: "job-2", Task: "book a table", Started: now.Add(-30 * time.Second)}},
		Last: &presence.Result{Task: "what the weather's like today", Outcome: "done", Text: "Sunny, high of 12.", At: now.Add(-3 * time.Minute)},
	}, now)
	want := `  Asleep, listening only for its name (for 9 minutes).
  Working on (for 30 seconds): book a table
  Finished 3 minutes ago: what the weather's like today
    Sunny, high of 12.
`
	if out.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out.String(), want)
	}

	out.Reset()
	describeBackground(&out, presence.State{Phase: presence.Unavailable, Since: now, Detail: `model "mimo" not found`}, now)
	if want := "  Cannot start, and is trying again (just now):\n    model \"mimo\" not found\n"; out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}

// Told to stop while it waits to try again, it stops then, not at the next
// try.
func TestStopsWhileWaitingToTryAgain(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	retryStartAfter, retryStartMax = time.Hour, time.Hour
	t.Cleanup(func() { retryStartAfter, retryStartMax = 5*time.Second, time.Minute })
	ctx, cancel := context.WithCancel(context.Background())
	tries := 0
	done := make(chan error, 1)
	go func() {
		done <- runBackground(ctx, func() error {
			tries++
			cancel()
			return &startError{errors.New("model not found")}
		}, nil, io.Discard)
	}()
	select {
	case err := <-done:
		if err != nil || tries != 1 {
			t.Fatalf("err %v after %d tries", err, tries)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("it waited out the retry before stopping")
	}
}
