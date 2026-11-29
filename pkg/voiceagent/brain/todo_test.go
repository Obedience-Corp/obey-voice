package brain

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/todos"
)

// bookList is one persona's list in an in-memory book.
type bookList struct {
	book    *todos.Book
	persona string
}

func (l bookList) Items() []todos.Item { return l.book.Items(l.persona) }
func (l bookList) Apply(action todos.Action, text, item string) ([]todos.Item, error) {
	return l.book.Apply(l.persona, action, text, item)
}

func newBookList(t *testing.T, texts ...string) bookList {
	t.Helper()
	book, _ := todos.Open("")
	l := bookList{book: book, persona: "first"}
	for _, text := range texts {
		if _, err := l.Apply(todos.Add, text, ""); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

func liveTodo(list TodoList) StreamOptions {
	return StreamOptions{ToolsEnabled: true, RouterToolsPolicy: RouterToolsDirect, BackgroundWorker: true, Todos: list}
}

func todoCall(args map[string]any) api.ToolCall {
	return api.ToolCall{ID: "todo-1", Function: api.ToolCallFunction{Name: todoToolName, Arguments: mustArgs(args)}}
}

func todoModel(t *testing.T, rounds ...[]api.ChatResponse) (*OllamaBrain, func() []api.ChatRequest) {
	t.Helper()
	o, sent := controlModel(t, rounds...)
	o.cfg.VoiceJobControl = false
	o.cfg.VoiceTodos = true
	o.cfg.ActivePersona = "first"
	return o, sent
}

// todoResult is the last todo result a request carried, as the tool
// returned it.
func todoResult(t *testing.T, req api.ChatRequest) string {
	t.Helper()
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if m := req.Messages[i]; m.Role == "tool" && m.ToolName == todoToolName {
			return strings.TrimPrefix(m.Content, "[tool:todo]\n")
		}
	}
	t.Fatal("no todo result in the request")
	return ""
}

// newestUser is the newest user message of a request.
func newestUser(req api.ChatRequest) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			return req.Messages[i].Content
		}
	}
	return ""
}

func TestTodoIsOfferedOnlyOnLiveDirectTurns(t *testing.T) {
	list := newBookList(t)
	o, _ := todoModel(t)
	off, _ := todoModel(t)
	off.cfg.VoiceTodos = false
	worker, _ := todoModel(t)
	worker.cfg.IsWorker = true
	with := func(f func(*StreamOptions)) StreamOptions {
		opts := liveTodo(list)
		f(&opts)
		return opts
	}
	for name, tc := range map[string]struct {
		brain *OllamaBrain
		opts  StreamOptions
		want  bool
	}{
		"live direct":    {o, liveTodo(list), true},
		"option off":     {off, liveTodo(list), false},
		"no list":        {o, liveTodo(nil), false},
		"worker":         {worker, liveTodo(list), false},
		"worker budget":  {o, with(func(s *StreamOptions) { s.WorkerBudget = &WorkerBudget{} }), false},
		"background":     {o, with(func(s *StreamOptions) { s.Background = true }), false},
		"continuation":   {o, with(func(s *StreamOptions) { s.AgentContinuation = true }), false},
		"discussion":     {o, with(func(s *StreamOptions) { s.Discussion = &discussion.Directive{} }), false},
		"tools off":      {o, with(func(s *StreamOptions) { s.ToolsEnabled = false }), false},
		"route only":     {o, with(func(s *StreamOptions) { s.RouterToolsPolicy = RouterToolsRouteOnly }), false},
		"retried input":  {o, with(func(s *StreamOptions) { s.RetryInput = true }), true},
		"transient read": {o, with(func(s *StreamOptions) { s.TransientHistory = true }), false},
	} {
		if got := hasTool(tc.brain.turnToolSession(t.Context(), tc.opts).tools(), todoToolName); got != tc.want {
			t.Errorf("%s: todo offered = %t", name, got)
		}
	}
}

// The persona calls the tool, gets the list back and keeps answering in the
// same turn.
func TestTodoCallReturnsTheListAndThePersonaCarriesOn(t *testing.T) {
	list := newBookList(t, "read the notes")
	o, sent := todoModel(t,
		calls(todoCall(map[string]any{"action": "add", "text": "write the summary"}), todoCall(map[string]any{"action": "start", "item": 1})),
		says("I've planned it out and started on the notes."),
	)
	turn := runRoutedTurn(t, o, "Read my notes and summarize them.", liveTodo(list))
	if turn.result.Err != nil || turn.result.Route != "" {
		t.Fatalf("turn: %+v", turn.result)
	}
	reqs := sent()
	if len(reqs) != 2 || !strings.Contains(turn.answer, "started on the notes") {
		t.Fatalf("requests = %d, answer %q", len(reqs), turn.answer)
	}
	if got := todoResult(t, reqs[1]); got != "Your list:\n1. [>] read the notes\n2. [ ] write the summary" {
		t.Fatalf("tool result = %q", got)
	}
	if got := list.Items(); len(got) != 2 || got[0].Status != todos.InProgress {
		t.Fatalf("list = %+v", got)
	}
	if !strings.Contains(newestUser(reqs[1]), "1. [>] read the notes") {
		t.Fatalf("the second round does not show the updated list: %q", newestUser(reqs[1]))
	}
}

func TestTodoAmbiguousItemIsAnErrorAndChangesNothing(t *testing.T) {
	list := newBookList(t, "read the notes", "read the mail")
	o, sent := todoModel(t, calls(todoCall(map[string]any{"action": "done", "item": "read"})), says("Which one did you mean?"))
	turn := runRoutedTurn(t, o, "That one's done.", liveTodo(list))
	if turn.result.Err != nil {
		t.Fatal(turn.result.Err)
	}
	got := todoResult(t, sent()[1])
	if !strings.HasPrefix(got, "error: ") || !strings.Contains(got, "1. read the notes; 2. read the mail") {
		t.Fatalf("tool result = %q", got)
	}
	for _, item := range list.Items() {
		if item.Status != todos.Pending {
			t.Fatalf("an ambiguous done changed the list: %+v", list.Items())
		}
	}
}

func TestTodoListGoesBesideTheNewestInputOnlyWhenItHasItems(t *testing.T) {
	empty := newBookList(t)
	o, sent := todoModel(t, says("Hi."))
	runRoutedTurn(t, o, "Hello.", liveTodo(empty))
	if user := newestUser(sent()[0]); strings.Contains(user, "working list") {
		t.Fatalf("an empty list was shown: %q", user)
	}

	list := newBookList(t, "read the notes")
	o, sent = todoModel(t, says("On it."))
	runRoutedTurn(t, o, "How's it going?", liveTodo(list))
	req := sent()[0]
	if user := newestUser(req); !strings.Contains(user, "working list") || !strings.Contains(user, "1. [ ] read the notes") {
		t.Fatalf("newest input = %q, want the list beside it", user)
	}
	if strings.Contains(req.Messages[0].Content, "read the notes") {
		t.Fatal("the list went into the system prompt")
	}

	unnamed, sent := todoModel(t, says("On it."))
	unnamed.cfg.ActivePersona = ""
	runRoutedTurn(t, unnamed, "How's it going?", liveTodo(list))
	if user := newestUser(sent()[0]); !strings.Contains(user, "1. [ ] read the notes") {
		t.Fatalf("with no persona named, newest input = %q, want the list beside it", user)
	}

	off, sent := todoModel(t, says("On it."))
	off.cfg.VoiceTodos = false
	runRoutedTurn(t, off, "How's it going?", liveTodo(list))
	if user := newestUser(sent()[0]); strings.Contains(user, "read the notes") {
		t.Fatalf("todos off still showed the list: %q", user)
	}
}

// A todo call changes only the persona's own list: it never hands the turn
// to a worker, alone or after the persona looked at local files.
func TestTodoRoundsDecideNoHandOff(t *testing.T) {
	list := newBookList(t)
	o, sent := todoModel(t,
		calls(named("list_files", map[string]any{"path": "."})),
		calls(todoCall(map[string]any{"action": "add", "text": "summarize"})),
		says("Planned."),
	)
	turn := runRoutedTurn(t, o, "Plan the summary.", liveTodo(list))
	if turn.result.Route != "" || turn.result.Err != nil || len(sent()) != 3 {
		t.Fatalf("turn = %+v after %d requests", turn.result, len(sent()))
	}
	if len(list.Items()) != 1 {
		t.Fatalf("list = %+v", list.Items())
	}
}

func TestTodoRefusalsReachTheModel(t *testing.T) {
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"add without text":  {map[string]any{"action": "add"}, "error: add needs text"},
		"done without item": {map[string]any{"action": "done"}, "error: done needs item"},
		"unknown action":    {map[string]any{"action": "list"}, "error: unknown action"},
		"item not text":     {map[string]any{"action": "done", "item": true}, `error: "item" must be`},
	} {
		t.Run(name, func(t *testing.T) {
			list := newBookList(t, "reply")
			o, sent := todoModel(t, calls(todoCall(tc.args)), says("Okay."))
			runRoutedTurn(t, o, "Do it.", liveTodo(list))
			if got := todoResult(t, sent()[1]); !strings.HasPrefix(got, tc.want) {
				t.Fatalf("tool result = %q, want %q", got, tc.want)
			}
		})
	}
}

// With it on, the tool is the only difference in the pinned live requests
// and the warm-up.
func TestTodoOnAddsOnlyTheTool(t *testing.T) {
	list := newBookList(t)
	got := liveDirectRequests(t, func(cfg *config.Config, opts *StreamOptions) {
		cfg.VoiceTodos = true
		opts.Todos = list
	})
	tool, err := json.Marshal(todoTool())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(got, string(tool)); n != 3 {
		t.Fatalf("todo appears %d times, want in both live requests and the warm-up", n)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "live_direct_requests.golden"))
	if err != nil {
		t.Fatal(err)
	}
	if stripped := strings.ReplaceAll(got, ","+string(tool), ""); stripped != string(want) {
		t.Fatalf("todos on changed more than the tool list\n got: %s\nwant: %s", stripped, want)
	}
}

// A hand-off after a todo round keeps that round whole in history: the user
// line, the todo call and its result.
func TestHandOffAfterTodoKeepsTheExchange(t *testing.T) {
	list := newBookList(t)
	o, sent := todoModel(t,
		calls(todoCall(map[string]any{"action": "add", "text": "search"})),
		calls(named("web_search", map[string]any{"query": "dogs"})),
	)
	turn := runRoutedTurn(t, o, "Plan and search.", liveTodo(list))
	if turn.result.Err != nil || turn.result.Route != "spawn" || len(sent()) != 2 {
		t.Fatalf("turn = %+v after %d requests", turn.result, len(sent()))
	}
	history := o.History()
	if len(history) != 3 || history[0].Role != "user" || history[1].Role != "assistant" || len(history[1].ToolCalls) != 1 ||
		history[2].Role != "tool" || history[2].ToolName != todoToolName {
		t.Fatalf("history = %+v", history)
	}
}

// A model that keeps adding the same item is refused each time, so the
// repeat guard ends the tool rounds.
func TestRepeatedTodoAddIsStopped(t *testing.T) {
	list := newBookList(t)
	add := calls(todoCall(map[string]any{"action": "add", "text": "summarize"}))
	o, sent := todoModel(t, add, add, add, add, says("Planned."))
	turn := runRoutedTurn(t, o, "Plan the summary.", liveTodo(list))
	reqs := sent()
	if turn.result.Err != nil || len(reqs) != 5 || len(reqs[4].Tools) != 0 {
		t.Fatalf("turn = %+v after %d requests", turn.result, len(reqs))
	}
	if got := todoResult(t, reqs[2]); !strings.HasPrefix(got, "error: that is already item 1") {
		t.Fatalf("repeated add = %q", got)
	}
	if len(list.Items()) != 1 {
		t.Fatalf("list = %+v", list.Items())
	}
}

// The context fit counts the list beside the newest input, as the final
// check does, so a full list trims old turns instead of refusing the turn.
func TestContextFitCountsTheTodoList(t *testing.T) {
	list := newBookList(t)
	for i := range todos.MaxItems {
		if _, err := list.Apply(todos.Add, fmt.Sprintf("%02d %s", i, strings.Repeat("step ", todos.MaxTextLen/5-1)), ""); err != nil {
			t.Fatal(err)
		}
	}
	o, sent := todoModel(t, says("Okay."))
	o.cfg.OllamaNumCtx, o.cfg.ContinuityNumCtxCeil, o.cfg.MaxHistory = 4096, 4096, 200
	o.cfg.ContinuitySoftLimitRatio = 0
	filler := strings.Repeat("words ", 70)
	for i := 0; i < 15; i++ {
		o.appendMessage(api.Message{Role: "user", Content: filler}, nil)
		o.appendMessage(api.Message{Role: "assistant", Content: filler}, nil)
	}
	turn := runRoutedTurn(t, o, "What next?", liveTodo(list))
	if turn.result.Err != nil || len(sent()) != 1 {
		t.Fatalf("turn = %+v after %d requests", turn.result, len(sent()))
	}
	if !strings.Contains(newestUser(sent()[0]), "19 step") {
		t.Fatal("the list was not shown beside the newest input")
	}
}
