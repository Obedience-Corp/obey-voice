package pipeline

import (
	"errors"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/todos"
)

// personaTodos is one persona's working list in the current session.
type personaTodos struct {
	p       *Pipeline
	book    *todos.Book
	persona string
	name    string
}

func (t personaTodos) Items() []todos.Item { return t.book.Items(t.persona) }

// Apply changes the list and shows the change; a change that could not be
// saved is still shown, with the error.
func (t personaTodos) Apply(action todos.Action, text, item string) ([]todos.Item, error) {
	items, err := t.book.Apply(t.persona, action, text, item)
	var saveErr *todos.SaveError
	if err != nil && !errors.As(err, &saveErr) {
		return items, err
	}
	if saveErr != nil {
		t.p.emit(events.Error{Stage: "todo", Message: saveErr.Error()})
	}
	changed := events.TodoChanged{Persona: t.persona, Name: t.name, Items: make([]events.TodoItem, len(items))}
	for i, it := range items {
		changed.Items[i] = events.TodoItem{Text: it.Text, Status: string(it.Status)}
	}
	t.p.emit(changed)
	return items, err
}

// todoList is the working list of the persona answering a turn: the
// admitted response's persona, else the active one. metrics may be nil, as
// for the warm-up.
func (p *Pipeline) todoList(metrics *turnMetrics) brain.TodoList {
	var cfg *config.Config
	if p.Agency != nil {
		cfg = p.Agency.currentConfig()
	}
	persona := personaKey(briefPersonaID(metrics, cfg))
	name := persona
	switch {
	case metrics != nil && strings.TrimSpace(metrics.response.DisplayName) != "":
		name = strings.TrimSpace(metrics.response.DisplayName)
	case cfg != nil && persona == personaKey(cfg.ActivePersona) && strings.TrimSpace(cfg.AgentName) != "":
		name = strings.TrimSpace(cfg.AgentName)
	}
	return personaTodos{p: p, book: p.todoBook(), persona: persona, name: name}
}

// turnTodos is the turn's working list where live says the turn answers a
// person, nil otherwise.
func (p *Pipeline) turnTodos(metrics *turnMetrics, live bool) brain.TodoList {
	if !live {
		return nil
	}
	return p.todoList(metrics)
}

// todoBook is the current session's lists, read from beside its session
// file the first time the session asks.
func (p *Pipeline) todoBook() *todos.Book {
	session := p.ConversationScope().SessionID
	p.todoMu.Lock()
	defer p.todoMu.Unlock()
	if p.todoLists != nil && p.todoSession == session {
		return p.todoLists
	}
	path := ""
	if p.TodosDir != "" && session != "" {
		var err error
		if path, err = todos.File(p.TodosDir, session); err != nil {
			p.emit(events.Error{Stage: "todo", Message: err.Error()})
		}
	}
	book, err := todos.Open(path)
	if err != nil {
		p.emit(events.Error{Stage: "todo", Message: err.Error()})
	}
	p.todoLists, p.todoSession = book, session
	return book
}

// clearTodos empties the session's lists with its conversation.
func (p *Pipeline) clearTodos() {
	if err := p.todoBook().Clear(); err != nil {
		p.emit(events.Error{Stage: "todo", Message: err.Error()})
	}
}
