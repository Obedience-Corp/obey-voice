package brain

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

var liveTodo = StreamOptions{ToolsEnabled: true, RouterToolsPolicy: RouterToolsDirect, BackgroundWorker: true, Todo: true}

func todoCall(args map[string]any) api.ToolCall {
	return api.ToolCall{ID: "todo-1", Function: api.ToolCallFunction{Name: todoToolName, Arguments: mustArgs(args)}}
}

func todoModel(t *testing.T, rounds ...[]api.ChatResponse) (*OllamaBrain, func() []api.ChatRequest) {
	t.Helper()
	config.SetConfigDirForTest(t, t.TempDir())
	o, sent := toolModel(t, true, func(w http.ResponseWriter, n int, req api.ChatRequest) {
		if n > len(rounds) {
			t.Errorf("request %d was not scripted", n)
			http.Error(w, "unscripted", http.StatusInternalServerError)
			return
		}
		enc := json.NewEncoder(w)
		for _, line := range rounds[n-1] {
			_ = enc.Encode(line)
		}
	})
	o.cfg.VoiceTodos = true
	return o, sent
}

// runTodo runs one turn and asserts it ended at the todo batch: nothing ran
// and no further request was sent.
func runTodo(t *testing.T, opts StreamOptions, rounds ...[]api.ChatResponse) *Todo {
	t.Helper()
	o, sent := todoModel(t, rounds...)
	turn := runRoutedTurn(t, o, "Put milk on my list.", opts)
	if turn.result.Route != TodoRoute || turn.result.Todo == nil {
		t.Fatalf("turn did not end at the todo call: %+v", turn.result)
	}
	if n := len(sent()); n != len(rounds) {
		t.Fatalf("requests = %d, want %d", n, len(rounds))
	}
	if ran := ranTools(turn.tools); len(ran) != 0 {
		t.Fatalf("tools ran: %v", ran)
	}
	if _, err := os.Stat(filepath.Join(o.workDir, "result")); !os.IsNotExist(err) {
		t.Fatal("a sibling wrote a file")
	}
	return turn.result.Todo
}

func TestTodoIsOfferedOnlyOnLiveDirectTurns(t *testing.T) {
	o, _ := todoModel(t)
	off, _ := todoModel(t)
	off.cfg.VoiceTodos = false
	worker, _ := todoModel(t)
	worker.cfg.IsWorker = true
	with := func(f func(*StreamOptions)) StreamOptions {
		opts := liveTodo
		f(&opts)
		return opts
	}
	for name, tc := range map[string]struct {
		brain *OllamaBrain
		opts  StreamOptions
		want  bool
	}{
		"live direct":     {o, liveTodo, true},
		"option off":      {off, liveTodo, false},
		"host cannot":     {o, with(func(s *StreamOptions) { s.Todo = false }), false},
		"worker":          {worker, liveTodo, false},
		"worker control":  {o, with(func(s *StreamOptions) { s.Control = NewWorkerControl(nil) }), false},
		"background":      {o, with(func(s *StreamOptions) { s.Background = true }), false},
		"continuation":    {o, with(func(s *StreamOptions) { s.AgentContinuation = true }), false},
		"retry":           {o, with(func(s *StreamOptions) { s.RetryInput = true }), false},
		"summary":         {o, with(func(s *StreamOptions) { s.OmitTurnInstruction = true }), false},
		"tools off":       {o, with(func(s *StreamOptions) { s.ToolsEnabled = false }), false},
		"route only":      {o, with(func(s *StreamOptions) { s.RouterToolsPolicy = RouterToolsRouteOnly }), false},
		"transient":       {o, with(func(s *StreamOptions) { s.TransientHistory = true }), false},
		"worker budgeted": {o, with(func(s *StreamOptions) { s.WorkerBudget = &WorkerBudget{} }), false},
	} {
		if got := hasTool(tc.brain.turnToolSession(t.Context(), tc.opts).tools(), todoToolName); got != tc.want {
			t.Errorf("%s: todo offered = %t", name, got)
		}
	}
	if worker.catchesTodo() || off.catchesTodo() || !o.catchesTodo() {
		t.Fatal("only a live brain with todos on may end a turn at a todo call")
	}
}

func TestTodoDecodesEachAction(t *testing.T) {
	for name, tc := range map[string]struct {
		args map[string]any
		want TodoRequest
	}{
		"add":            {map[string]any{"action": "add", "text": " buy milk "}, TodoRequest{Action: TodoAdd, Text: "buy milk"}},
		"list":           {map[string]any{"action": "list"}, TodoRequest{Action: TodoList}},
		"list ignores":   {map[string]any{"action": "list", "item": "2"}, TodoRequest{Action: TodoList}},
		"done by number": {map[string]any{"action": "done", "item": "2"}, TodoRequest{Action: TodoDone, Item: "2"}},
		"done unquoted":  {map[string]any{"action": "done", "item": 2}, TodoRequest{Action: TodoDone, Item: "2"}},
		"remove by text": {map[string]any{"action": "remove", "item": "milk"}, TodoRequest{Action: TodoRemove, Item: "milk"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := runTodo(t, liveTodo, calls(todoCall(tc.args)))
			if got.Refusal != "" || got.Request == nil || *got.Request != tc.want {
				t.Fatalf("todo = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestTodoRefusesWhatItCannotDecode(t *testing.T) {
	truncated := toolResponse([]api.ToolCall{todoCall(map[string]any{"action": "list"})})
	truncated.DoneReason = "length"
	add := todoCall(map[string]any{"action": "add", "text": "buy milk"})
	for name, tc := range map[string]struct {
		round  []api.ChatResponse
		want   TodoRefusal
		action TodoAction
	}{
		"add without text":    {calls(todoCall(map[string]any{"action": "add"})), TodoMissing, TodoAdd},
		"add with blank text": {calls(todoCall(map[string]any{"action": "add", "text": "  "})), TodoMissing, TodoAdd},
		"done without item":   {calls(todoCall(map[string]any{"action": "done"})), TodoMissing, TodoDone},
		"remove without item": {calls(todoCall(map[string]any{"action": "remove", "text": "milk"})), TodoMissing, TodoRemove},
		"unknown action":      {calls(todoCall(map[string]any{"action": "clear"})), TodoMalformed, ""},
		"missing action":      {calls(todoCall(map[string]any{"text": "milk"})), TodoMalformed, ""},
		"extra field":         {calls(todoCall(map[string]any{"action": "list", "all": true})), TodoMalformed, ""},
		"item not text":       {calls(todoCall(map[string]any{"action": "done", "item": true})), TodoMalformed, ""},
		"fractional item":     {calls(todoCall(map[string]any{"action": "done", "item": 1.5})), TodoMalformed, ""},
		"beside a search":     {calls(add, named("web_search", map[string]any{"query": "milk"})), TodoNotAlone, ""},
		"beside a write":      {calls(named("write_file", map[string]any{"path": "result", "content": "x"}), add), TodoNotAlone, ""},
		"beside a hand-off":   {calls(add, named(backgroundWorkTool, nil)), TodoNotAlone, ""},
		"two different calls": {calls(add, todoCall(map[string]any{"action": "list"})), TodoNotAlone, ""},
		"truncated":           {[]api.ChatResponse{truncated}, TodoIncomplete, ""},
		"not offered":         {calls(add), TodoNotOffered, ""},
	} {
		t.Run(name, func(t *testing.T) {
			opts := liveTodo
			if tc.want == TodoNotOffered {
				opts.Todo = false
			}
			got := runTodo(t, opts, tc.round)
			if got.Request != nil || got.Refusal != tc.want || got.Action != tc.action {
				t.Fatalf("todo = %+v, want refusal %q for %q", got, tc.want, tc.action)
			}
		})
	}
}

func TestTodoCountsIdenticalCallsOnce(t *testing.T) {
	add := todoCall(map[string]any{"action": "add", "text": "buy milk"})
	got := runTodo(t, liveTodo, calls(add, add))
	if got.Request == nil || got.Request.Text != "buy milk" {
		t.Fatalf("todo = %+v", got)
	}
}

// Words before the call are sent and kept; words after it are neither.
func TestTodoEndsWhatTheRoundSays(t *testing.T) {
	round := []api.ChatResponse{
		{Message: api.Message{Role: "assistant", Content: "Sure. "}},
		{Message: api.Message{Role: "assistant", ToolCalls: []api.ToolCall{todoCall(map[string]any{"action": "add", "text": "buy milk"})}}},
		{Message: api.Message{Role: "assistant", Content: "Added it!"}},
		{Message: api.Message{Role: "assistant"}, Done: true, DoneReason: "stop"},
	}
	o, _ := todoModel(t, round)
	turn := runRoutedTurn(t, o, "Put milk on my list.", liveTodo)
	got := turn.result.Todo
	if got == nil || got.Request == nil || got.Spoken != "Sure." || turn.answer != "Sure. " {
		t.Fatalf("todo = %+v, answer = %q", got, turn.answer)
	}
}

// With the option off, a todo call is an unknown tool as before and the turn
// goes on.
func TestTodoOffLeavesTheCallToTheToolLoop(t *testing.T) {
	o, sent := todoModel(t, calls(todoCall(map[string]any{"action": "list"})), says("I have no list tool."))
	o.cfg.VoiceTodos = false
	turn := runRoutedTurn(t, o, "What's on my list?", liveTodo)
	if turn.result.Route == TodoRoute || turn.result.Todo != nil || len(sent()) != 2 {
		t.Fatalf("todo off ended the turn: %+v after %d requests", turn.result, len(sent()))
	}
}

// With it on, the tool is the only difference, in the live request and in
// the warm-up alike, and it sits after job_control.
func TestTodoOnAddsOnlyTheTool(t *testing.T) {
	got := liveDirectRequests(t, func(cfg *config.Config, opts *StreamOptions) {
		cfg.VoiceTodos = true
		opts.Todo = true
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

	o, _ := todoModel(t)
	o.cfg.VoiceJobControl = true
	opts := liveTodo
	opts.JobControl = true
	var names []string
	for _, tool := range o.turnToolSession(t.Context(), opts).tools() {
		names = append(names, tool.Function.Name)
	}
	if joined := strings.Join(names, " "); !strings.Contains(joined, "job_control todo") {
		t.Fatalf("tools = %q, want todo right after job_control", joined)
	}
}

// A failed response is a refusal: nothing in it ran and nothing is retried.
func TestTodoInAFailedResponseIsRefused(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	o, sent := toolModel(t, true, func(w http.ResponseWriter, n int, req api.ChatRequest) {
		_ = json.NewEncoder(w).Encode(api.ChatResponse{Message: api.Message{Role: "assistant", ToolCalls: []api.ToolCall{todoCall(map[string]any{"action": "add", "text": "buy milk"})}}})
		_, _ = w.Write([]byte(`{"error":"runner crashed"}` + "\n"))
	})
	o.cfg.VoiceTodos = true
	turn := runRoutedTurn(t, o, "Put milk on my list.", liveTodo)
	got := turn.result.Todo
	if turn.result.Route != TodoRoute || got == nil || got.Refusal != TodoIncomplete || turn.result.Err == nil || !turn.result.Recovered {
		t.Fatalf("failed response: %+v todo=%+v", turn.result, got)
	}
	if len(sent()) != 1 || len(turn.tools) != 0 {
		t.Fatalf("requests=%d tools=%+v", len(sent()), turn.tools)
	}
}
