// Package presence is how an assistant with no window says what it is doing.
// The background conversation keeps a small state file up to date (asleep,
// listening, paused for the chat, cannot start and why, what it is working
// on), and `background status` reads it. It can also raise desktop
// notifications for work that starts and ends, so a request handed to a job
// does not vanish from the user's point of view.
package presence

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// Phase is what the background conversation is doing.
type Phase string

const (
	// Starting: loading models, not yet listening.
	Starting Phase = "starting"
	// Asleep: only the name is listened for.
	Asleep Phase = "asleep"
	// Listening: awake, in a conversation.
	Listening Phase = "listening"
	// Paused: the chat is open and has the microphone.
	Paused Phase = "paused"
	// Unavailable: it could not start, and is trying again. Detail says why.
	Unavailable Phase = "unavailable"
)

const (
	fileName = "state.json"
	// textLimit keeps a task or a result to a line in status and to what a
	// notification shows.
	textLimit = 200
)

// Job is one piece of background work in progress.
type Job struct {
	ID      string    `json:"id"`
	Task    string    `json:"task"`
	Started time.Time `json:"started"`
}

// Result is how the most recent piece of work ended.
type Result struct {
	Task string `json:"task"`
	// Outcome is "done", "failed" or "stopped".
	Outcome string    `json:"outcome"`
	Text    string    `json:"text,omitempty"`
	At      time.Time `json:"at"`
}

// State is the file's content.
type State struct {
	PID    int       `json:"pid"`
	Phase  Phase     `json:"phase"`
	Since  time.Time `json:"since"`
	Detail string    `json:"detail,omitempty"`
	Jobs   []Job     `json:"jobs,omitempty"`
	Last   *Result   `json:"last,omitempty"`
}

// Dir is the per-user, per-product directory for things that last as long as
// the login session. The runtime directory is cleaned at logout; the shared
// temporary directory needs the uid in the name.
func Dir(slug string) string {
	if dir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); dir != "" {
		return filepath.Join(dir, slug)
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("%s-%d", slug, os.Getuid()))
}

// Read returns what the background conversation of the product last said it
// was doing. os.ErrNotExist means none has run in this login session.
func Read(slug string) (State, error) {
	var state State
	data, err := os.ReadFile(filepath.Join(Dir(slug), fileName))
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, fmt.Errorf("presence: read state: %w", err)
	}
	return state, nil
}

// Notifier raises one desktop notification.
type Notifier func(title, body string)

// Tracker keeps the state file of one background conversation.
type Tracker struct {
	path   string
	name   string
	notify Notifier
	now    func() time.Time

	mu    sync.Mutex
	state State
	// before is the phase to go back to when the chat closes.
	before Phase
	// warned is the reason last notified for not starting, so a retry every
	// few seconds does not raise the same notification again.
	warned string
}

// Open starts keeping state for the product named by slug, shown to the user
// as name. notify may be nil. A state file that cannot be written is
// reported once by the returned error and the tracker still works for
// notifications.
func Open(slug, name string, notify Notifier) (*Tracker, error) {
	t := &Tracker{path: filepath.Join(Dir(slug), fileName), name: name, notify: notify, now: time.Now}
	t.state = State{PID: os.Getpid(), Phase: Starting, Since: t.now()}
	if err := os.MkdirAll(filepath.Dir(t.path), 0o700); err != nil {
		return t, fmt.Errorf("presence: create %s: %w", filepath.Dir(t.path), err)
	}
	return t, t.write()
}

// Close removes the state file: nothing is running to describe.
func (t *Tracker) Close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	_ = os.Remove(t.path)
}

// Set records a new phase. Jobs and the last result are kept.
func (t *Tracker) Set(phase Phase) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state.Phase == Unavailable && (phase == Asleep || phase == Listening) && t.warned != "" {
		t.warned = ""
		t.send(t.name+" is back", "Listening for its name again.")
	}
	t.setLocked(phase, "")
}

// Unavailable records that the conversation could not start, and why. The
// first time a reason is seen it is also notified.
func (t *Tracker) Unavailable(reason string) {
	if t == nil {
		return
	}
	reason = oneLine(reason)
	t.mu.Lock()
	defer t.mu.Unlock()
	if reason != t.warned {
		t.warned = reason
		t.send(t.name+" cannot start", reason)
	}
	t.state.Jobs = nil
	t.setLocked(Unavailable, reason)
}

// Pause records that the chat has the microphone, and Resume that it gave it
// back.
func (t *Tracker) Pause() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state.Phase != Paused {
		t.before = t.state.Phase
	}
	t.setLocked(Paused, "")
}

// Resume goes back to asleep: a conversation the chat released starts asleep.
func (t *Tracker) Resume() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	phase := t.before
	if phase == "" || phase == Listening {
		phase = Asleep
	}
	t.setLocked(phase, "")
}

func (t *Tracker) setLocked(phase Phase, detail string) {
	if t.state.Phase == phase && t.state.Detail == detail {
		return
	}
	t.state.Phase, t.state.Detail, t.state.Since = phase, detail, t.now()
	_ = t.write()
}

// Follow has t learn about background work from the conversation's events.
// The returned function stops it.
func (t *Tracker) Follow(bus *events.Bus) (stop func()) {
	if t == nil || bus == nil {
		return func() {}
	}
	return bus.SubscribeAll(func(e events.Event) {
		switch e := e.(type) {
		case events.JobStarted:
			t.started(e.ID, e.Task)
		case events.JobFinished:
			t.ended(e.ID, e.Task, "done", e.Summary)
		case events.JobFailed:
			t.ended(e.ID, e.Task, "failed", e.Err)
		case events.JobAborted:
			t.ended(e.ID, e.Task, "stopped", "")
		case events.Resting:
			if e.Asleep {
				t.Set(Asleep)
			} else {
				t.Set(Listening)
			}
		}
	})
}

func (t *Tracker) started(id, task string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, job := range t.state.Jobs {
		if job.ID == id {
			return
		}
	}
	task = clip(task)
	t.state.Jobs = append(t.state.Jobs, Job{ID: id, Task: task, Started: t.now()})
	_ = t.write()
	t.send(t.name+" is working on it", task)
}

func (t *Tracker) ended(id, task, outcome, text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	kept := t.state.Jobs[:0]
	for _, job := range t.state.Jobs {
		if job.ID != id {
			kept = append(kept, job)
			continue
		}
		if task == "" {
			task = job.Task
		}
	}
	t.state.Jobs = kept
	task, text = clip(task), clip(text)
	t.state.Last = &Result{Task: task, Outcome: outcome, Text: text, At: t.now()}
	_ = t.write()
	title := map[string]string{
		"done":    t.name + " finished",
		"failed":  t.name + " could not finish",
		"stopped": t.name + " stopped working on it",
	}[outcome]
	body := task
	if text != "" {
		body = task + "\n" + text
	}
	t.send(title, body)
}

func (t *Tracker) send(title, body string) {
	if t.notify != nil {
		t.notify(title, body)
	}
}

// write replaces the file in one step, so a reader never sees half of it.
func (t *Tracker) write() error {
	data, err := json.Marshal(t.state)
	if err != nil {
		return err
	}
	tmp := t.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, t.path)
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func clip(s string) string {
	s = oneLine(s)
	if r := []rune(s); len(r) > textLimit {
		return string(r[:textLimit-1]) + "…"
	}
	return s
}
