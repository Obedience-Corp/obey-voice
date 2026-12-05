// Package timers keeps the user's timers, reminders and stopwatches: a file
// of pending moments, and a scheduler that fires each one once when it comes
// due. A stopwatch never fires; it counts up until it is stopped.
package timers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LateAfter is how long past its due time a timer fires before it is
// announced as late, with the time it was due.
const LateAfter = time.Minute

// maxWait caps how long the scheduler sleeps before it reads the wall clock
// again. Go's timers run on a clock that stops while the computer sleeps, so
// one long wait would fire late after a sleep.
const maxWait = 30 * time.Second

// Timer is one pending timer or reminder. Length is what an "in" timer was
// set for; it is zero for a reminder at a clock time. Prompt, when set, is a
// request to run when it comes due, for the persona Persona names.
//
// A repeating timer has Every, and Left is how many times it has still to go
// off, counting the one at DueAt. Each time it fires it moves on by Every
// and stays the same timer, until none are left.
type Timer struct {
	ID      string        `json:"id"`
	Label   string        `json:"label,omitempty"`
	DueAt   time.Time     `json:"due_at"`
	Length  time.Duration `json:"length,omitempty"`
	Prompt  string        `json:"prompt,omitempty"`
	Persona string        `json:"persona,omitempty"`
	Every   time.Duration `json:"every,omitempty"`
	Left    int           `json:"left,omitempty"`
}

// Repeats reports whether t goes off more than once.
func (t Timer) Repeats() bool { return t.Every > 0 }

// LastAt is when t goes off for the last time.
func (t Timer) LastAt() time.Time {
	if !t.Repeats() || t.Left <= 1 {
		return t.DueAt
	}
	return t.DueAt.Add(time.Duration(t.Left-1) * t.Every)
}

// Stopwatch is a running stopwatch: it counts up from StartedAt, a wall
// clock time, so it keeps counting across a restart or a sleep.
type Stopwatch struct {
	ID        string    `json:"id"`
	Label     string    `json:"label,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// Elapsed is how long the stopwatch has run at now.
func (w Stopwatch) Elapsed(now time.Time) time.Duration {
	return max(now.Round(0).Sub(w.StartedAt.Round(0)), 0)
}

// Fired is a timer that came due, Late after DueAt. For a repeating timer,
// Timer is as it stood at this time, and Left counts this one.
type Fired struct {
	Timer
	Late time.Duration
}

// Clock is the scheduler's time source.
type Clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) Stopper
}

// Stopper cancels a pending AfterFunc.
type Stopper interface{ Stop() bool }

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func (systemClock) AfterFunc(d time.Duration, f func()) Stopper { return time.AfterFunc(d, f) }

// SystemClock is the real clock.
func SystemClock() Clock { return systemClock{} }

type record struct {
	NextID      int         `json:"next_id"`
	Timers      []Timer     `json:"timers"`
	Stopwatches []Stopwatch `json:"stopwatches,omitempty"`
}

// Scheduler holds the pending timers, saves them to its file on every
// change, and fires each one once at its due time after Start.
type Scheduler struct {
	path  string
	clock Clock
	loc   *time.Location

	mu      sync.Mutex
	timers  []Timer
	watches []Stopwatch
	nextID  int
	onFire  func(Fired)
	onError func(error)
	wake    Stopper
	started bool
	closed  bool
}

// Open reads the timers saved at path. A missing file is no timers. An
// unreadable one is reported, and the scheduler starts with none.
func Open(path string, clock Clock, loc *time.Location) (*Scheduler, error) {
	if clock == nil {
		clock = SystemClock()
	}
	if loc == nil {
		loc = time.Local
	}
	s := &Scheduler{path: path, clock: clock, loc: loc}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("read timers: %w", err)
	}
	var rec record
	if err := json.Unmarshal(data, &rec); err != nil {
		return s, fmt.Errorf("read timers %s: %w", path, err)
	}
	s.timers, s.watches, s.nextID = rec.Timers, rec.Stopwatches, rec.NextID
	ids := make([]string, 0, len(s.timers)+len(s.watches))
	for _, t := range s.timers {
		ids = append(ids, t.ID)
	}
	for _, w := range s.watches {
		ids = append(ids, w.ID)
	}
	for _, id := range ids {
		if n, err := strconv.Atoi(id); err == nil && n > s.nextID {
			s.nextID = n
		}
	}
	return s, nil
}

// Location is the zone times are read and said in.
func (s *Scheduler) Location() *time.Location { return s.loc }

// Now is the current time in the scheduler's zone.
func (s *Scheduler) Now() time.Time { return s.clock.Now().Round(0).In(s.loc) }

// Start begins firing timers. Any that fell due before it, as while the app
// was closed, fire now, once. onFire runs outside the scheduler's lock;
// onError hears a failed save. It reports whether this call started them:
// later calls, and calls after Close, do nothing.
func (s *Scheduler) Start(onFire func(Fired), onError func(error)) bool {
	s.mu.Lock()
	if s.started || s.closed {
		s.mu.Unlock()
		return false
	}
	s.started, s.onFire, s.onError = true, onFire, onError
	s.mu.Unlock()
	s.fireDue()
	return true
}

// Close stops firing. Pending timers stay saved.
func (s *Scheduler) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.wake != nil {
		s.wake.Stop()
		s.wake = nil
	}
}

// Set adds a timer due at due and saves it.
func (s *Scheduler) Set(due time.Time, label string, length time.Duration) (Timer, error) {
	return s.Add(Timer{DueAt: due, Label: label, Length: length})
}

// Add saves t as a new timer, numbered by the scheduler.
func (s *Scheduler) Add(t Timer) (Timer, error) {
	added, err := s.AddAll([]Timer{t})
	if err != nil {
		return Timer{}, err
	}
	return added[0], nil
}

// AddAll saves ts as new timers, numbered in order, in one write: all of
// them or, when the save fails, none.
func (s *Scheduler) AddAll(ts []Timer) ([]Timer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	before, next := s.timers, s.nextID
	s.timers = slices.Clone(s.timers)
	added := make([]Timer, len(ts))
	for i, t := range ts {
		s.nextID++
		t.ID = strconv.Itoa(s.nextID)
		t.Label, t.Prompt = strings.TrimSpace(t.Label), strings.TrimSpace(t.Prompt)
		t.DueAt = t.DueAt.Round(0).In(s.loc)
		if t.Every <= 0 {
			t.Every, t.Left = 0, 0
		} else {
			t.Left = max(t.Left, 1)
		}
		added[i] = t
		s.timers = append(s.timers, t)
	}
	if err := s.saveLocked(); err != nil {
		s.timers, s.nextID = before, next
		return nil, err
	}
	s.armLocked()
	return added, nil
}

// List is the pending timers, soonest first.
func (s *Scheduler) List() []Timer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sortedLocked()
}

// Cancel removes the one timer ref names: its id, or a label that matches
// exactly one timer. An empty ref names every timer. When ref names no timer
// or several, nothing is removed and matches lists them.
func (s *Scheduler) Cancel(ref string) (cancelled *Timer, matches []Timer, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	matches = s.matchLocked(ref)
	if len(matches) != 1 {
		return nil, matches, nil
	}
	keep := slices.DeleteFunc(slices.Clone(s.timers), func(t Timer) bool { return t.ID == matches[0].ID })
	before := s.timers
	s.timers = keep
	if err := s.saveLocked(); err != nil {
		s.timers = before
		return nil, matches, err
	}
	s.armLocked()
	return &matches[0], matches, nil
}

// Edit changes the one timer ref names, matched as Cancel matches, in place:
// change gets a copy and returns it as it should be. The timer keeps its
// number and is saved, and the scheduler wakes for its new due time. When ref
// names no timer or several, nothing changes and matches lists them.
func (s *Scheduler) Edit(ref string, change func(Timer) Timer) (before, after *Timer, matches []Timer, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	matches = s.matchLocked(ref)
	if len(matches) != 1 {
		return nil, nil, matches, nil
	}
	old := matches[0]
	edited := change(old)
	edited.ID = old.ID
	edited.Label, edited.Prompt = strings.TrimSpace(edited.Label), strings.TrimSpace(edited.Prompt)
	edited.DueAt = edited.DueAt.Round(0).In(s.loc)
	prior := s.timers
	s.timers = slices.Clone(s.timers)
	for i := range s.timers {
		if s.timers[i].ID == old.ID {
			s.timers[i] = edited
		}
	}
	if err := s.saveLocked(); err != nil {
		s.timers = prior
		return nil, nil, matches, err
	}
	s.armLocked()
	return &old, &edited, matches, nil
}

func (s *Scheduler) matchLocked(ref string) []Timer {
	return matchRef(s.sortedLocked(), ref, func(t Timer) (string, string) { return t.ID, t.Label })
}

// StartStopwatch starts a stopwatch counting up from now and saves it.
func (s *Scheduler) StartStopwatch(label string) (Stopwatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	w := Stopwatch{ID: strconv.Itoa(s.nextID), Label: strings.TrimSpace(label), StartedAt: s.clock.Now().Round(0).In(s.loc)}
	s.watches = append(s.watches, w)
	if err := s.saveLocked(); err != nil {
		s.watches = s.watches[:len(s.watches)-1]
		return Stopwatch{}, err
	}
	return w, nil
}

// Stopwatches is the running stopwatches, the first started first.
func (s *Scheduler) Stopwatches() []Stopwatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sortedWatchesLocked()
}

// StopStopwatch stops and removes the one stopwatch ref names, as Cancel
// does for a timer; an empty ref names every stopwatch, so it stops the only
// one running. It returns the stopwatch as it stood when stopped.
func (s *Scheduler) StopStopwatch(ref string) (stopped *Stopwatch, matches []Stopwatch, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	matches = matchRef(s.sortedWatchesLocked(), ref, func(w Stopwatch) (string, string) { return w.ID, w.Label })
	if len(matches) != 1 {
		return nil, matches, nil
	}
	before := s.watches
	s.watches = slices.DeleteFunc(slices.Clone(s.watches), func(w Stopwatch) bool { return w.ID == matches[0].ID })
	if err := s.saveLocked(); err != nil {
		s.watches = before
		return nil, matches, err
	}
	return &matches[0], matches, nil
}

func (s *Scheduler) sortedWatchesLocked() []Stopwatch {
	out := slices.Clone(s.watches)
	slices.SortStableFunc(out, func(a, b Stopwatch) int { return a.StartedAt.Compare(b.StartedAt) })
	return out
}

// matchRef is the entries ref names: its number, else the entries whose label
// is ref, else those whose label holds it. An empty ref names them all.
func matchRef[T any](all []T, ref string, key func(T) (id, label string)) []T {
	ref = strings.ToLower(strings.Join(strings.Fields(ref), " "))
	for _, prefix := range []string{"timer ", "reminder ", "stopwatch ", "number ", "#"} {
		ref = strings.TrimPrefix(ref, prefix)
	}
	if ref == "" {
		return all
	}
	for _, e := range all {
		if id, _ := key(e); id == ref {
			return []T{e}
		}
	}
	var exact, partial []T
	for _, e := range all {
		_, label := key(e)
		label = strings.ToLower(label)
		switch {
		case label == ref:
			exact = append(exact, e)
		case label != "" && strings.Contains(label, ref):
			partial = append(partial, e)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return partial
}

func (s *Scheduler) sortedLocked() []Timer {
	out := slices.Clone(s.timers)
	slices.SortStableFunc(out, func(a, b Timer) int { return a.DueAt.Compare(b.DueAt) })
	return out
}

// fireDue fires every timer that has come due, removing it from the file
// before it is announced so a restart cannot fire it again.
func (s *Scheduler) fireDue() {
	s.mu.Lock()
	if !s.started || s.closed {
		s.mu.Unlock()
		return
	}
	now := s.clock.Now().Round(0)
	var due, keep []Timer
	for _, t := range s.timers {
		if t.DueAt.After(now) {
			keep = append(keep, t)
			continue
		}
		due = append(due, t)
		if next, ok := t.following(now); ok {
			keep = append(keep, next)
		}
	}
	var err error
	if len(due) > 0 {
		s.timers = keep
		err = s.saveLocked()
	}
	s.armLocked()
	onFire, onError := s.onFire, s.onError
	s.mu.Unlock()
	if err != nil && onError != nil {
		onError(err)
	}
	slices.SortStableFunc(due, func(a, b Timer) int { return a.DueAt.Compare(b.DueAt) })
	for _, t := range due {
		if onFire != nil {
			onFire(Fired{Timer: t, Late: max(now.Sub(t.DueAt), 0)})
		}
	}
}

// following is a repeating timer moved on past now, after it fired at its
// DueAt. Times missed while the app was closed or the computer slept are
// used up, not fired, so it still ends when it said it would. ok is false
// when none are left.
func (t Timer) following(now time.Time) (Timer, bool) {
	if !t.Repeats() || t.Left <= 1 {
		return Timer{}, false
	}
	steps := int(now.Sub(t.DueAt)/t.Every) + 1
	if steps >= t.Left {
		return Timer{}, false
	}
	t.DueAt = t.DueAt.Add(time.Duration(steps) * t.Every)
	t.Left -= steps
	if t.Length > 0 {
		t.Length = t.Every
	}
	return t, true
}

func (s *Scheduler) armLocked() {
	if s.wake != nil {
		s.wake.Stop()
		s.wake = nil
	}
	if !s.started || s.closed || len(s.timers) == 0 {
		return
	}
	next := s.timers[0].DueAt
	for _, t := range s.timers[1:] {
		if t.DueAt.Before(next) {
			next = t.DueAt
		}
	}
	wait := min(max(next.Sub(s.clock.Now().Round(0)), 0), maxWait)
	s.wake = s.clock.AfterFunc(wait, s.fireDue)
}

// saveLocked rewrites the file atomically: a temporary file renamed over it.
func (s *Scheduler) saveLocked() error {
	next := s.nextID
	if len(s.timers) == 0 && len(s.watches) == 0 {
		next = 0
	}
	data, err := json.MarshalIndent(record{NextID: next, Timers: s.sortedLocked(), Stopwatches: s.sortedWatchesLocked()}, "", "  ")
	if err != nil {
		return fmt.Errorf("save timers: %w", err)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("save timers: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".timers-*.json")
	if err != nil {
		return fmt.Errorf("save timers: %w", err)
	}
	_, werr := tmp.Write(append(data, '\n'))
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("save timers: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("save timers: %w", err)
	}
	s.nextID = next
	return nil
}
