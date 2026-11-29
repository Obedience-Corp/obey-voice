package pipeline

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/todos"
)

func todoAction(kv ...any) api.ToolCall {
	args := api.NewToolCallFunctionArguments()
	for i := 0; i+1 < len(kv); i += 2 {
		args.Set(kv[i].(string), kv[i+1])
	}
	return api.ToolCall{ID: "todo-1", Function: api.ToolCallFunction{Name: "todo", Arguments: args}}
}

func todoReply(text string) []api.ChatResponse {
	return []api.ChatResponse{{Message: api.Message{Role: "assistant", Content: text}, Done: true, DoneReason: "stop"}}
}

// todoHarness is a live persona with todos on whose session lists are kept
// in dir, recording each TodoChanged event.
type todoHarness struct {
	*personaControlHarness
	mu      sync.Mutex
	changes []events.TodoChanged
}

func newTodoHarness(t *testing.T, dir, session string) *todoHarness {
	t.Helper()
	h := &todoHarness{personaControlHarness: newPersonaControlHarness(t, func(c *config.Config) { c.VoiceTodos = true })}
	h.p.TodosDir = dir
	if err := h.p.BeginConversationIdentity(session); err != nil {
		t.Fatal(err)
	}
	events.Subscribe(h.p.Events, func(e events.TodoChanged) {
		h.mu.Lock()
		h.changes = append(h.changes, e)
		h.mu.Unlock()
	})
	return h
}

// as makes persona the one the host answers as.
func (h *todoHarness) as(persona string) {
	cfg := h.cfg.Clone()
	cfg.ActivePersona = persona
	h.a.ReplaceWorker(h.worker, cfg, nil)
}

func (h *todoHarness) lastChange(t *testing.T) events.TodoChanged {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.changes) == 0 {
		t.Fatal("no TodoChanged event")
	}
	return h.changes[len(h.changes)-1]
}

func texts(items []todos.Item) []string {
	var out []string
	for _, item := range items {
		out = append(out, item.Text+":"+string(item.Status))
	}
	return out
}

// The persona updates its list and keeps answering in the same turn; the
// update is shown, not spoken.
func TestTodoUpdateIsShownAndThePersonaCarriesOn(t *testing.T) {
	for _, voice := range []bool{false, true} {
		t.Run(map[bool]string{false: "typed", true: "spoken"}[voice], func(t *testing.T) { todoUpdateIsShown(t, voice) })
	}
}

func todoUpdateIsShown(t *testing.T, voice bool) {
	h := newTodoHarness(t, t.TempDir(), "todo-session")
	r := h.turn(voice, "Read my notes and summarize them.", replies(
		batch(todoAction("action", "add", "text", "read the notes"), todoAction("action", "start", "item", "1")),
		todoReply("I'm reading your notes now."),
	))
	if r.err != nil || r.chats != 2 || r.jobs != 0 {
		t.Fatalf("err=%v requests=%d jobs=%d", r.err, r.chats, r.jobs)
	}
	if !slices.Contains(r.tools[0], "todo") {
		t.Fatalf("todo was not offered: %v", r.tools[0])
	}
	if strings.Join(r.spoken, " | ") != "I'm reading your notes now." {
		t.Fatalf("spoken = %q, want only the answer", r.spoken)
	}
	change := h.lastChange(t)
	if change.Persona != "robin" || change.Name != "Robin" || len(change.Items) != 1 || change.Items[0] != (events.TodoItem{Text: "read the notes", Status: "in_progress"}) {
		t.Fatalf("change = %+v", change)
	}
}

func TestTodoListsAreSeparatePerPersonaInOneSession(t *testing.T) {
	h := newTodoHarness(t, t.TempDir(), "group-session")
	h.turn(false, "Plan the trip.", replies(batch(todoAction("action", "add", "text", "book the train")), todoReply("Planned.")))
	h.as("sage")
	h.turn(false, "Plan dinner.", replies(batch(todoAction("action", "add", "text", "buy bread")), todoReply("Planned.")))
	if change := h.lastChange(t); change.Persona != "sage" || len(change.Items) != 1 || change.Items[0].Text != "buy bread" {
		t.Fatalf("second persona's change = %+v", change)
	}
	h.as("robin")
	if got := texts(h.p.todoList(nil).Items()); !slices.Equal(got, []string{"book the train:pending"}) {
		t.Fatalf("first persona's list = %v", got)
	}

	metrics := newTurnMetrics()
	metrics.response.PersonaID, metrics.response.DisplayName = "sage", "Sage"
	if got := texts(h.p.todoList(metrics).Items()); !slices.Equal(got, []string{"buy bread:pending"}) {
		t.Fatalf("list for the admitted response's persona = %v", got)
	}
}

// Resuming a session brings its lists back; a new session starts empty; a
// cleared conversation empties them.
func TestTodoListsFollowTheSession(t *testing.T) {
	dir := t.TempDir()
	first := newTodoHarness(t, dir, "saved-session")
	first.turn(false, "Plan it.", replies(batch(todoAction("action", "add", "text", "read the notes"), todoAction("action", "add", "text", "reply")), todoReply("Planned.")))

	resumed := newTodoHarness(t, dir, "saved-session")
	if got := texts(resumed.p.todoList(nil).Items()); !slices.Equal(got, []string{"read the notes:pending", "reply:pending"}) {
		t.Fatalf("resumed list = %v", got)
	}
	r := resumed.turn(false, "The notes are read.", replies(batch(todoAction("action", "done", "item", "notes")), todoReply("Good.")))
	if r.err != nil {
		t.Fatal(r.err)
	}
	if change := resumed.lastChange(t); change.Items[0].Status != "completed" {
		t.Fatalf("change after resume = %+v", change)
	}

	fresh := newTodoHarness(t, dir, "new-session")
	if got := fresh.p.todoList(nil).Items(); len(got) != 0 {
		t.Fatalf("a new session started with %v", texts(got))
	}

	if err := resumed.p.ClearConversation(); err != nil {
		t.Fatal(err)
	}
	if got := resumed.p.todoList(nil).Items(); len(got) != 0 {
		t.Fatalf("a cleared conversation kept %v", texts(got))
	}
	again := newTodoHarness(t, dir, "saved-session")
	if got := again.p.todoList(nil).Items(); len(got) != 0 {
		t.Fatalf("a cleared conversation's lists came back: %v", texts(got))
	}
}

// Words that match more than one item reach the model as an error; nothing
// changes and nothing is shown.
func TestTodoAmbiguousItemChangesNothing(t *testing.T) {
	h := newTodoHarness(t, t.TempDir(), "todo-session")
	h.turn(false, "Plan it.", replies(batch(todoAction("action", "add", "text", "read the notes"), todoAction("action", "add", "text", "read the mail")), todoReply("Planned.")))
	h.mu.Lock()
	before := len(h.changes)
	h.mu.Unlock()
	r := h.turn(false, "Reading is done.", replies(batch(todoAction("action", "done", "item", "read")), todoReply("Which one?")))
	if r.err != nil || r.chats != 2 {
		t.Fatalf("err=%v requests=%d", r.err, r.chats)
	}
	h.mu.Lock()
	after := len(h.changes)
	h.mu.Unlock()
	if after != before {
		t.Fatal("an ambiguous done was shown as a change")
	}
	if got := texts(h.p.todoList(nil).Items()); !slices.Equal(got, []string{"read the notes:pending", "read the mail:pending"}) {
		t.Fatalf("list = %v", got)
	}
}

func TestTodoOffOffersNoTool(t *testing.T) {
	h := newPersonaControlHarness(t)
	r := h.turn(false, "Plan it.", replies(todoReply("Okay.")))
	if r.err != nil || slices.Contains(r.tools[0], "todo") {
		t.Fatalf("err=%v tools=%v", r.err, r.tools)
	}
}

// The warm-up offers the tools the first turn does, so that turn's prompt is
// already read. The warm-up sends a second, tools-free request after the
// first; the turn starts only once both are in, so neither is counted as the
// turn's.
func TestTodoWarmupOffersTheTool(t *testing.T) {
	h := newTodoHarness(t, t.TempDir(), "todo-session")
	h.p.StartWarmup(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	var warm []string
	for warm == nil {
		h.personaControlHarness.mu.Lock()
		if len(h.tools) >= 2 {
			warm = h.tools[0]
		}
		h.personaControlHarness.mu.Unlock()
		if warm == nil && time.Now().After(deadline) {
			t.Fatal("no warm-up request")
		}
		time.Sleep(5 * time.Millisecond)
	}
	r := h.turn(false, "How is it going?", replies(todoReply("Fine.")))
	if r.err != nil || !slices.Contains(warm, "todo") || strings.Join(warm, " ") != strings.Join(r.tools[0], " ") {
		t.Fatalf("warm-up tools %v, first turn %v (err %v)", warm, r.tools, r.err)
	}
}
