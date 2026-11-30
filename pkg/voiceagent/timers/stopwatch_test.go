package timers

import (
	"path/filepath"
	"testing"
	"time"
)

// A stopwatch counts up from the wall clock, keeps counting across a
// restart, never fires, and stops by number, label, or as the only one.
func TestStopwatchCountsUpAndStops(t *testing.T) {
	clock := &fakeClock{now: start}
	path := filepath.Join(t.TempDir(), "timers.json")
	s := open(t, path, clock)
	var fired firings
	s.Start(fired.fire, func(err error) { t.Error(err) })

	run, err := s.StartStopwatch(" run ")
	if err != nil {
		t.Fatal(err)
	}
	tea := mustSet(t, s, start.Add(time.Hour), "tea", time.Hour)
	if run.ID == tea.ID {
		t.Fatalf("the stopwatch and the timer share number %s", run.ID)
	}
	clock.advance(12*time.Minute + 30*time.Second)
	if got := run.Elapsed(clock.Now()); got != 12*time.Minute+30*time.Second {
		t.Fatalf("elapsed = %v", got)
	}
	if n := len(fired.all()); n != 0 {
		t.Fatalf("a stopwatch fired: %+v", fired.all())
	}

	clock.advance(time.Minute)
	reopened := open(t, path, clock)
	got := reopened.Stopwatches()
	if len(got) != 1 || got[0].Label != "run" || got[0].Elapsed(clock.Now()) != 13*time.Minute+30*time.Second {
		t.Fatalf("after a restart = %+v", got)
	}
	if next := mustSet(t, reopened, start.Add(2*time.Hour), "bread", time.Hour); next.ID == run.ID || next.ID == tea.ID {
		t.Fatalf("a new timer took number %s", next.ID)
	}
	if cancelled, _, _ := reopened.Cancel(run.ID); cancelled != nil {
		t.Fatal("cancelling a timer took the stopwatch's number")
	}

	walk, err := reopened.StartStopwatch("walk")
	if err != nil {
		t.Fatal(err)
	}
	if stopped, matches, _ := reopened.StopStopwatch(""); stopped != nil || len(matches) != 2 {
		t.Fatalf("an empty ref with two running stopped %+v, matched %d", stopped, len(matches))
	}
	if stopped, _, _ := reopened.StopStopwatch("stopwatch " + walk.ID); stopped == nil || stopped.Label != "walk" {
		t.Fatalf("stop by number = %+v", stopped)
	}
	if stopped, _, _ := reopened.StopStopwatch(""); stopped == nil || stopped.Label != "run" {
		t.Fatalf("stop the only one = %+v", stopped)
	}
	if left := open(t, path, clock).Stopwatches(); len(left) != 0 {
		t.Fatalf("the file still holds %+v", left)
	}
}

// Wall-clock elapsed: a clock that jumps forward, as after a sleep, counts.
func TestStopwatchCountsAcrossAClockJump(t *testing.T) {
	clock := &fakeClock{now: start}
	s := open(t, filepath.Join(t.TempDir(), "timers.json"), clock)
	w, err := s.StartStopwatch("")
	if err != nil {
		t.Fatal(err)
	}
	clock.mu.Lock()
	clock.now = clock.now.Add(3 * time.Hour)
	clock.mu.Unlock()
	if got := w.Elapsed(clock.Now()); got != 3*time.Hour {
		t.Fatalf("elapsed after a jump = %v", got)
	}
	if got := w.Elapsed(start.Add(-time.Minute)); got != 0 {
		t.Fatalf("elapsed before it started = %v", got)
	}
}
