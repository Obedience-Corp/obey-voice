package timers

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// fakeClock runs AfterFunc callbacks only when the test advances it.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	pending []*fakeWake
}

type fakeWake struct {
	clock *fakeClock
	at    time.Time
	f     func()
	done  bool
}

func (w *fakeWake) Stop() bool {
	w.clock.mu.Lock()
	defer w.clock.mu.Unlock()
	was := !w.done
	w.done = true
	return was
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) Stopper {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := &fakeWake{clock: c, at: c.now.Add(d), f: f}
	c.pending = append(c.pending, w)
	return w
}

// advance moves the clock forward in steps no longer than the scheduler's
// longest wait, running each wake that comes due.
func (c *fakeClock) advance(d time.Duration) {
	end := c.Now().Add(d)
	for {
		c.mu.Lock()
		var next *fakeWake
		for _, w := range c.pending {
			if !w.done && !w.at.After(end) && (next == nil || w.at.Before(next.at)) {
				next = w
			}
		}
		if next == nil {
			c.now = end
			c.mu.Unlock()
			return
		}
		next.done = true
		if next.at.After(c.now) {
			c.now = next.at
		}
		c.mu.Unlock()
		next.f()
	}
}

type firings struct {
	mu  sync.Mutex
	got []Fired
}

func (f *firings) fire(x Fired) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, x)
}

func (f *firings) all() []Fired {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Fired(nil), f.got...)
}

var start = time.Date(2026, 11, 28, 16, 0, 0, 0, time.UTC)

func mustSet(t *testing.T, s *Scheduler, due time.Time, label string, length time.Duration) Timer {
	t.Helper()
	timer, err := s.Set(due, label, length)
	if err != nil {
		t.Fatal(err)
	}
	return timer
}

func open(t *testing.T, path string, clock Clock) *Scheduler {
	t.Helper()
	s, err := Open(path, clock, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestTimerFiresOnceAtItsTime(t *testing.T) {
	clock := &fakeClock{now: start}
	path := filepath.Join(t.TempDir(), "timers.json")
	s := open(t, path, clock)
	var fired firings
	s.Start(fired.fire, func(err error) { t.Error(err) })
	if _, err := s.Set(start.Add(10*time.Minute), "tea", 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	clock.advance(10*time.Minute - time.Second)
	if n := len(fired.all()); n != 0 {
		t.Fatalf("fired %d times before it was due", n)
	}
	clock.advance(time.Second)
	got := fired.all()
	if len(got) != 1 || got[0].Label != "tea" || got[0].Late != 0 || !got[0].DueAt.Equal(start.Add(10*time.Minute)) {
		t.Fatalf("fired = %+v, want tea once, on time", got)
	}
	clock.advance(time.Hour)
	if n := len(fired.all()); n != 1 {
		t.Fatalf("fired %d times, want once", n)
	}
	if left := s.List(); len(left) != 0 {
		t.Fatalf("pending after firing = %+v", left)
	}
	reopened := open(t, path, clock)
	if left := reopened.List(); len(left) != 0 {
		t.Fatalf("the file still holds %+v after firing", left)
	}
}

func TestCancelledTimerNeverFires(t *testing.T) {
	clock := &fakeClock{now: start}
	s := open(t, filepath.Join(t.TempDir(), "timers.json"), clock)
	var fired firings
	s.Start(fired.fire, nil)
	tea, _ := s.Set(start.Add(5*time.Minute), "tea", 5*time.Minute)
	if _, err := s.Set(start.Add(20*time.Minute), "call the vet", 0); err != nil {
		t.Fatal(err)
	}
	cancelled, _, err := s.Cancel(tea.ID)
	if err != nil || cancelled == nil || cancelled.ID != tea.ID {
		t.Fatalf("Cancel(%q) = %+v, %v", tea.ID, cancelled, err)
	}
	clock.advance(time.Hour)
	got := fired.all()
	if len(got) != 1 || got[0].Label != "call the vet" {
		t.Fatalf("fired = %+v, want only the vet reminder", got)
	}
}

func TestEditedTimerFiresAtItsNewTimeAndKeepsItsNumber(t *testing.T) {
	clock := &fakeClock{now: start}
	path := filepath.Join(t.TempDir(), "timers.json")
	s := open(t, path, clock)
	var fired firings
	s.Start(fired.fire, func(err error) { t.Error(err) })
	tea := mustSet(t, s, start.Add(10*time.Minute), "tea", 10*time.Minute)
	bread := mustSet(t, s, start.Add(time.Hour), "bread", time.Hour)

	before, after, _, err := s.Edit("tea", func(x Timer) Timer {
		x.DueAt, x.Length, x.Label, x.Prompt = start.Add(30*time.Minute), 30*time.Minute, " green tea ", " pour it "
		x.ID = "99"
		return x
	})
	if err != nil || before == nil || after == nil || before.Label != "tea" || after.ID != tea.ID || after.Label != "green tea" || after.Prompt != "pour it" {
		t.Fatalf("Edit = %+v, %+v, %v", before, after, err)
	}
	if _, after, _, err = s.Edit(bread.ID, func(x Timer) Timer { x.DueAt = start.Add(5 * time.Minute); return x }); err != nil || after.Label != "bread" || after.Length != time.Hour {
		t.Fatalf("moving bread earlier = %+v, %v", after, err)
	}
	if next := mustSet(t, s, start.Add(2*time.Hour), "", 0); next.ID != "3" {
		t.Fatalf("the next timer is number %s, want 3", next.ID)
	}
	saved := open(t, path, clock).List()
	if len(saved) != 3 || saved[0].ID != bread.ID || !saved[0].DueAt.Equal(start.Add(5*time.Minute)) ||
		saved[1].ID != tea.ID || saved[1].Label != "green tea" || saved[1].Prompt != "pour it" || !saved[1].DueAt.Equal(start.Add(30*time.Minute)) {
		t.Fatalf("saved = %+v", saved)
	}

	clock.advance(5 * time.Minute)
	if got := fired.all(); len(got) != 1 || got[0].ID != bread.ID || got[0].Late != 0 {
		t.Fatalf("at 5 minutes fired %+v, want bread on time", got)
	}
	clock.advance(25*time.Minute - time.Second)
	if n := len(fired.all()); n != 1 {
		t.Fatalf("fired %d times before the tea timer's new time, want only bread", n)
	}
	clock.advance(time.Second)
	if got := fired.all(); len(got) != 2 || got[1].ID != tea.ID || got[1].Label != "green tea" || got[1].Late != 0 {
		t.Fatalf("at 30 minutes fired %+v, want green tea on time", got)
	}
	clock.advance(90 * time.Minute)
	if n := len(fired.all()); n != 3 {
		t.Fatalf("fired %d times by two hours, want 3: bread, tea and the third, none at an old time", n)
	}
}

func TestRepeatingTimerFiresEachTimeThenStops(t *testing.T) {
	clock := &fakeClock{now: start}
	path := filepath.Join(t.TempDir(), "timers.json")
	s := open(t, path, clock)
	var fired firings
	s.Start(fired.fire, func(err error) { t.Error(err) })
	added, err := s.AddAll([]Timer{
		{DueAt: start.Add(15 * time.Minute), Length: 15 * time.Minute, Label: "stretch", Every: 15 * time.Minute, Left: 3},
		{DueAt: start.Add(time.Hour), Label: "call"},
	})
	if err != nil || len(added) != 2 || added[0].ID != "1" || added[1].ID != "2" {
		t.Fatalf("AddAll = %+v, %v", added, err)
	}
	if last := added[0].LastAt(); !last.Equal(start.Add(45 * time.Minute)) {
		t.Fatalf("LastAt = %v, want 45 minutes in", last)
	}
	clock.advance(15 * time.Minute)
	if list := open(t, path, clock).List(); len(list) != 2 || list[0].ID != "1" || list[0].Left != 2 || !list[0].DueAt.Equal(start.Add(30*time.Minute)) {
		t.Fatalf("after the first time, saved = %+v", list)
	}
	clock.advance(time.Hour)
	var stretches []time.Time
	for _, f := range fired.all() {
		if f.ID == "1" {
			stretches = append(stretches, f.DueAt)
		}
	}
	want := []time.Time{start.Add(15 * time.Minute), start.Add(30 * time.Minute), start.Add(45 * time.Minute)}
	if !slices.EqualFunc(stretches, want, time.Time.Equal) {
		t.Fatalf("the repeat fired at %v, want %v", stretches, want)
	}
	if left := s.List(); len(left) != 0 {
		t.Fatalf("pending after the last time = %+v", left)
	}
}

func TestRepeatMissedWhileClosedFiresOnceAndKeepsItsEnd(t *testing.T) {
	clock := &fakeClock{now: start}
	path := filepath.Join(t.TempDir(), "timers.json")
	if _, err := open(t, path, clock).Add(Timer{DueAt: start.Add(10 * time.Minute), Label: "water", Every: 10 * time.Minute, Left: 5}); err != nil {
		t.Fatal(err)
	}
	clock.advance(35 * time.Minute)
	s := open(t, path, clock)
	var fired firings
	s.Start(fired.fire, nil)
	if got := fired.all(); len(got) != 1 || !got[0].DueAt.Equal(start.Add(10*time.Minute)) || got[0].Late != 25*time.Minute {
		t.Fatalf("on start fired %+v, want the missed time once, late", got)
	}
	if list := s.List(); len(list) != 1 || list[0].Left != 2 || !list[0].DueAt.Equal(start.Add(40*time.Minute)) || !list[0].LastAt().Equal(start.Add(50*time.Minute)) {
		t.Fatalf("after the missed times, pending = %+v", list)
	}
	clock.advance(time.Hour)
	if n := len(fired.all()); n != 3 {
		t.Fatalf("fired %d times, want 3: once for the missed times, then at 40 and 50 minutes", n)
	}
}

func TestEditNeedsOneMatch(t *testing.T) {
	clock := &fakeClock{now: start}
	s := open(t, filepath.Join(t.TempDir(), "timers.json"), clock)
	mustSet(t, s, start.Add(5*time.Minute), "tea", 5*time.Minute)
	mustSet(t, s, start.Add(9*time.Minute), "tea", 9*time.Minute)
	rename := func(x Timer) Timer { x.Label = "coffee"; return x }
	for ref, want := range map[string]int{"bread": 0, "tea": 2} {
		before, after, matches, err := s.Edit(ref, rename)
		if err != nil || before != nil || after != nil || len(matches) != want {
			t.Fatalf("Edit(%q) = %+v, %+v, %d matches, %v; want %d matches and no change", ref, before, after, len(matches), err, want)
		}
	}
	for _, x := range s.List() {
		if x.Label != "tea" {
			t.Fatalf("an edit that matched no single timer changed %+v", x)
		}
	}
}

func TestCancelMatchesOneTimer(t *testing.T) {
	clock := &fakeClock{now: start}
	s := open(t, filepath.Join(t.TempDir(), "timers.json"), clock)
	first, _ := s.Set(start.Add(5*time.Minute), "tea", 5*time.Minute)
	mustSet(t, s, start.Add(9*time.Minute), "tea", 9*time.Minute)
	mustSet(t, s, start.Add(20*time.Minute), "call the vet", 0)

	cancelled, matches, err := s.Cancel("tea")
	if err != nil || cancelled != nil || len(matches) != 2 {
		t.Fatalf("an ambiguous label cancelled %+v, matches %+v, err %v", cancelled, matches, err)
	}
	if n := len(s.List()); n != 3 {
		t.Fatalf("an ambiguous cancel left %d timers, want 3", n)
	}
	if cancelled, _, _ = s.Cancel("vet"); cancelled == nil || cancelled.Label != "call the vet" {
		t.Fatalf("a label part naming one timer cancelled %+v", cancelled)
	}
	if cancelled, _, _ = s.Cancel("timer " + first.ID); cancelled == nil || cancelled.ID != first.ID {
		t.Fatalf("cancel by number cancelled %+v", cancelled)
	}
	if cancelled, matches, _ = s.Cancel("bread"); cancelled != nil || len(matches) != 0 {
		t.Fatalf("an unknown label cancelled %+v, matches %+v", cancelled, matches)
	}
	if cancelled, _, _ = s.Cancel(""); cancelled == nil || cancelled.Label != "tea" {
		t.Fatalf("an empty ref with one timer left cancelled %+v", cancelled)
	}
}

func TestListIsSoonestFirst(t *testing.T) {
	clock := &fakeClock{now: start}
	s := open(t, filepath.Join(t.TempDir(), "timers.json"), clock)
	mustSet(t, s, start.Add(time.Hour), "later", 0)
	mustSet(t, s, start.Add(time.Minute), "sooner", time.Minute)
	list := s.List()
	if len(list) != 2 || list[0].Label != "sooner" || list[1].Label != "later" {
		t.Fatalf("List = %+v", list)
	}
}

// A timer that fell due while the app was closed fires once, late, when the
// next run starts; the run after that does not fire it again.
func TestDueWhileClosedFiresOnceLate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "timers.json")
	clock := &fakeClock{now: start}
	before := open(t, path, clock)
	if _, err := before.Set(start.Add(15*time.Minute), "stretch", 0); err != nil {
		t.Fatal(err)
	}
	before.Close()

	clock.now = start.Add(2 * time.Hour)
	next := open(t, path, clock)
	var fired firings
	next.Start(fired.fire, func(err error) { t.Error(err) })
	got := fired.all()
	if len(got) != 1 || got[0].Label != "stretch" || got[0].Late != time.Hour+45*time.Minute {
		t.Fatalf("on start fired %+v, want stretch once, 1h45m late", got)
	}
	next.Close()

	again := open(t, path, clock)
	var refired firings
	again.Start(refired.fire, nil)
	clock.advance(time.Hour)
	if n := len(refired.all()); n != 0 {
		t.Fatalf("a restart fired %d timers again", n)
	}
}

// Nothing fires before Start, so a host can subscribe to the notice first.
func TestNothingFiresBeforeStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "timers.json")
	clock := &fakeClock{now: start}
	s := open(t, path, clock)
	mustSet(t, s, start.Add(time.Minute), "early", time.Minute)
	clock.advance(time.Hour)
	if len(clock.pending) != 0 {
		t.Fatal("an unstarted scheduler armed a wake")
	}
	var fired firings
	s.Start(fired.fire, nil)
	if got := fired.all(); len(got) != 1 || got[0].Late != 59*time.Minute {
		t.Fatalf("Start fired %+v", got)
	}
}

func TestFileRoundTripsAndIDsRestartWhenEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "timers.json")
	clock := &fakeClock{now: start}
	s := open(t, path, clock)
	a, _ := s.Set(start.Add(time.Minute), "a", time.Minute)
	b, _ := s.Set(start.Add(2*time.Minute), "b", 2*time.Minute)
	if a.ID != "1" || b.ID != "2" {
		t.Fatalf("ids = %q, %q", a.ID, b.ID)
	}
	reopened := open(t, path, clock)
	list := reopened.List()
	if len(list) != 2 || list[1].Label != "b" || list[1].Length != 2*time.Minute || !list[1].DueAt.Equal(b.DueAt) {
		t.Fatalf("reopened = %+v", list)
	}
	if c, _ := reopened.Set(start.Add(3*time.Minute), "c", 0); c.ID != "3" {
		t.Fatalf("next id after reopening = %q, want 3", c.ID)
	}
	for _, id := range []string{"1", "2", "3"} {
		if _, _, err := reopened.Cancel(id); err != nil {
			t.Fatal(err)
		}
	}
	if d, _ := reopened.Set(start.Add(time.Minute), "d", 0); d.ID != "1" {
		t.Fatalf("id after the list emptied = %q, want 1", d.ID)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("the directory holds %d files, want only timers.json", len(entries))
	}
}

func TestUnreadableFileStartsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "timers.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path, &fakeClock{now: start}, time.UTC)
	if err == nil || s == nil || len(s.List()) != 0 {
		t.Fatalf("Open = %v, %v", s, err)
	}
}

// A computer that sleeps stops Go's timers, so the scheduler never waits
// longer than maxWait before it reads the wall clock again.
func TestWaitIsCapped(t *testing.T) {
	clock := &fakeClock{now: start}
	s := open(t, filepath.Join(t.TempDir(), "timers.json"), clock)
	s.Start(func(Fired) {}, nil)
	mustSet(t, s, start.Add(3*time.Hour), "late", 0)
	clock.mu.Lock()
	defer clock.mu.Unlock()
	last := clock.pending[len(clock.pending)-1]
	if wait := last.at.Sub(start); wait != maxWait {
		t.Fatalf("armed for %v, want %v", wait, maxWait)
	}
}
