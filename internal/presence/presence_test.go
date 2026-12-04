package presence

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

type note struct{ title, body string }

func tracked(t *testing.T) (*Tracker, *[]note) {
	t.Helper()
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	var notes []note
	tracker, err := Open("nora", "Nora", func(title, body string) { notes = append(notes, note{title, body}) })
	if err != nil {
		t.Fatal(err)
	}
	return tracker, &notes
}

func read(t *testing.T) State {
	t.Helper()
	state, err := Read("nora")
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestStatusCanReadWhatTheAssistantIsDoing(t *testing.T) {
	tracker, _ := tracked(t)
	if got := read(t); got.Phase != Starting || got.PID != os.Getpid() {
		t.Fatalf("at open: %+v, want starting with this process's pid", got)
	}
	tracker.Set(Asleep)
	if got := read(t).Phase; got != Asleep {
		t.Fatalf("phase %q, want asleep", got)
	}
	tracker.Close()
	if _, err := Read("nora"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("after close: %v, want no state", err)
	}
}

// The chat opening pauses it whatever it was doing, and it comes back
// asleep: the name wakes it again.
func TestTheChatPausesItAndItComesBackAsleep(t *testing.T) {
	tracker, _ := tracked(t)
	tracker.Set(Listening)
	tracker.Pause()
	if got := read(t).Phase; got != Paused {
		t.Fatalf("phase %q, want paused", got)
	}
	tracker.Resume()
	if got := read(t).Phase; got != Asleep {
		t.Fatalf("phase %q after the chat closed, want asleep", got)
	}
}

// Work handed to a job is visible while it runs and after it ends, in status
// and on the desktop, including when nobody hears the spoken result.
func TestWorkIsShownWhileItRunsAndWhenItEnds(t *testing.T) {
	tracker, notes := tracked(t)
	bus := events.NewBus()
	t.Cleanup(tracker.Follow(bus))

	bus.Emit(events.JobStarted{ID: "job-1", Task: "what the weather's like today"})
	got := read(t)
	if len(got.Jobs) != 1 || got.Jobs[0].Task != "what the weather's like today" {
		t.Fatalf("jobs %+v, want the one that started", got.Jobs)
	}
	if len(*notes) != 1 || !strings.Contains((*notes)[0].title, "working") {
		t.Fatalf("notifications %+v, want one saying it is working", *notes)
	}

	bus.Emit(events.JobFinished{ID: "job-1", Task: "what the weather's like today", Summary: "Sunny,\n  high of 12."})
	got = read(t)
	if len(got.Jobs) != 0 {
		t.Fatalf("jobs %+v after it finished, want none", got.Jobs)
	}
	if got.Last == nil || got.Last.Outcome != "done" || got.Last.Text != "Sunny, high of 12." {
		t.Fatalf("last result %+v, want done with the summary on one line", got.Last)
	}
	if len(*notes) != 2 || !strings.Contains((*notes)[1].body, "Sunny") {
		t.Fatalf("notifications %+v, want a second with the result", *notes)
	}

	bus.Emit(events.JobStarted{ID: "job-2", Task: "book a table"})
	bus.Emit(events.JobFailed{ID: "job-2", Err: "no network"})
	if last := read(t).Last; last == nil || last.Outcome != "failed" || last.Task != "book a table" || last.Text != "no network" {
		t.Fatalf("last result %+v, want job-2 failed with its task and reason", last)
	}
}

// A retry every few seconds must not raise the same notification each time.
func TestNotStartingIsNotifiedOncePerReasonAndThenThatItIsBack(t *testing.T) {
	tracker, notes := tracked(t)
	for range 3 {
		tracker.Unavailable(`model "mimo" not found`)
	}
	got := read(t)
	if got.Phase != Unavailable || got.Detail != `model "mimo" not found` {
		t.Fatalf("state %+v, want unavailable with the reason", got)
	}
	if len(*notes) != 1 {
		t.Fatalf("%d notifications for one reason, want 1", len(*notes))
	}
	tracker.Unavailable("ollama is not running")
	if len(*notes) != 2 {
		t.Fatalf("%d notifications after a new reason, want 2", len(*notes))
	}
	tracker.Set(Listening)
	if len(*notes) != 3 || !strings.Contains((*notes)[2].title, "back") {
		t.Fatalf("notifications %+v, want a third saying it is back", *notes)
	}
	if got := read(t); got.Phase != Listening || got.Detail != "" {
		t.Fatalf("state %+v, want listening with no reason left", got)
	}
}

func TestALongTaskIsCutToALine(t *testing.T) {
	tracker, _ := tracked(t)
	tracker.started("job-1", strings.Repeat("é", 500))
	if got := []rune(read(t).Jobs[0].Task); len(got) != textLimit || got[len(got)-1] != '…' {
		t.Fatalf("task is %d characters, want %d ending in an ellipsis", len(got), textLimit)
	}
}

func TestANilTrackerDoesNothing(t *testing.T) {
	var tracker *Tracker
	tracker.Set(Asleep)
	tracker.Pause()
	tracker.Resume()
	tracker.Unavailable("x")
	tracker.Follow(events.NewBus())()
	tracker.Close()
}

func TestAppleScriptQuoting(t *testing.T) {
	if got, want := appleQuote(`say "hi" \ café`), `"say \"hi\" \\ café"`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestSinceMovesOnlyWhenThePhaseChanges(t *testing.T) {
	tracker, _ := tracked(t)
	at := time.Date(2026, 12, 3, 0, 30, 0, 0, time.UTC)
	tracker.now = func() time.Time { return at }
	tracker.Set(Asleep)
	at = at.Add(time.Hour)
	tracker.Set(Asleep)
	if got := read(t).Since; !got.Equal(at.Add(-time.Hour)) {
		t.Fatalf("since %v, want when it fell asleep", got)
	}
}

// An agent's chat says when it falls asleep and wakes; status follows.
func TestFollowsFallingAsleepAndWaking(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	tracker, err := Open("nora", "Nora", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tracker.Close()
	bus := events.NewBus()
	defer tracker.Follow(bus)()
	for _, asleep := range []bool{true, false} {
		bus.Emit(events.Resting{Asleep: asleep})
		want := Listening
		if asleep {
			want = Asleep
		}
		state, err := Read("nora")
		if err != nil || state.Phase != want {
			t.Fatalf("asleep %v: phase %q, %v", asleep, state.Phase, err)
		}
	}
}
