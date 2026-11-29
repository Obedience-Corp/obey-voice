package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

func todoBatch(kv ...any) []api.ChatResponse {
	args := api.NewToolCallFunctionArguments()
	for i := 0; i+1 < len(kv); i += 2 {
		args.Set(kv[i].(string), kv[i+1])
	}
	return batch(api.ToolCall{ID: "todo-1", Function: api.ToolCallFunction{Name: "todo", Arguments: args}})
}

// newTodoHarness is a live persona with todos on whose list is a file in a
// temp dir, holding initial when it is not empty.
func newTodoHarness(t *testing.T, initial string) (*personaControlHarness, string) {
	t.Helper()
	h := newPersonaControlHarness(t, func(c *config.Config) { c.VoiceTodos = true })
	path := filepath.Join(t.TempDir(), "todo.md")
	h.a.todoPath = path
	if initial != "" {
		writeTodo(t, path, initial)
	}
	return h, path
}

func writeTodo(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTodo(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

// todoTurn asserts the turn's whole effect: one model request, no live tool,
// no job, the host's line spoken after any preamble, and shown saved as the
// reply.
func todoTurn(t *testing.T, h *personaControlHarness, voice bool, utterance string, round []api.ChatResponse, spoken []string, shown string) {
	t.Helper()
	r := h.turn(voice, utterance, replies(round))
	if r.err != nil {
		t.Fatalf("turn: %v", r.err)
	}
	if r.chats != 1 || r.live != 0 || r.jobs != 0 {
		t.Fatalf("requests=%d live tools=%d jobs=%d", r.chats, r.live, r.jobs)
	}
	if !hasTool(r.tools[0], "todo") {
		t.Fatalf("todo was not offered: %v", r.tools[0])
	}
	if strings.Join(r.spoken, " | ") != strings.Join(spoken, " | ") {
		t.Fatalf("spoken = %q, want %q", r.spoken, spoken)
	}
	last := r.added[len(r.added)-1]
	if r.added[0].Role != "user" || last.Role != "assistant" || last.Content != shown {
		t.Fatalf("saved reply = %q, want %q", last.Content, shown)
	}
}

func hasTool(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

func TestTodoAddWritesTheFileAndSpeaksTheHostLine(t *testing.T) {
	for _, voice := range []bool{false, true} {
		t.Run(fmt.Sprintf("voice=%t", voice), func(t *testing.T) {
			h, path := newTodoHarness(t, "# Shopping\n\n- [x] call the vet\nkeep this line\n")
			line := `Added "buy milk". You have 1 thing on your list.`
			todoTurn(t, h, voice, "Put milk on my list.", todoBatch("action", "add", "text", "buy milk"), []string{line}, line)
			if got := readTodo(t, path); got != "# Shopping\n\n- [x] call the vet\n- [ ] buy milk\nkeep this line\n" {
				t.Fatalf("file = %q", got)
			}
		})
	}
}

func TestTodoSeesEditsMadeOutsideTheApp(t *testing.T) {
	h, path := newTodoHarness(t, "")
	line := `Added "buy milk". You have 1 thing on your list.`
	todoTurn(t, h, false, "Put milk on my list.", todoBatch("action", "add", "text", "buy milk"), []string{line}, line)
	writeTodo(t, path, readTodo(t, path)+"- [ ] eggs\n")
	done := `Ticked off "eggs". You have 1 thing on your list.`
	todoTurn(t, h, false, "Eggs are done.", todoBatch("action", "done", "item", "2"), []string{done}, done)
	if got := readTodo(t, path); got != "- [ ] buy milk\n- [x] eggs\n" {
		t.Fatalf("file = %q", got)
	}
}

func TestTodoListReadsTenAndShowsAll(t *testing.T) {
	var file strings.Builder
	file.WriteString("Weekend\n- [x] already done\n")
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&file, "- [ ] task %d\n", i)
	}
	h, path := newTodoHarness(t, file.String())
	var spoken, shown strings.Builder
	spoken.WriteString("You have 12 things on your list.")
	shown.WriteString("You have 12 things on your list:")
	for i := 1; i <= 12; i++ {
		if i <= 10 {
			fmt.Fprintf(&spoken, " %d, task %d.", i, i)
		}
		fmt.Fprintf(&shown, "\n%d. task %d", i, i)
	}
	spoken.WriteString(" And 2 more.")
	todoTurn(t, h, false, "What's on my list?", todoBatch("action", "list"), []string{spoken.String()}, shown.String())
	if got := readTodo(t, path); got != file.String() {
		t.Fatalf("list changed the file: %q", got)
	}
}

func TestTodoListEmpty(t *testing.T) {
	h, _ := newTodoHarness(t, "- [x] done already\n")
	todoTurn(t, h, false, "What's on my list?", todoBatch("action", "list"), []string{todoEmptyLine}, todoEmptyLine)
}

func TestTodoAmbiguousItemChangesNothing(t *testing.T) {
	const initial = "- [ ] buy milk\n- [ ] call the vet\n- [ ] milk the cow\n"
	for _, action := range []string{"done", "remove"} {
		t.Run(action, func(t *testing.T) {
			h, path := newTodoHarness(t, initial)
			spoken := `More than one item matches "milk". 1, buy milk. 3, milk the cow. Which one?`
			shown := "More than one item matches \"milk\":\n1. buy milk\n3. milk the cow\nWhich one?"
			todoTurn(t, h, false, "Milk is done.", todoBatch("action", action, "item", "milk"), []string{spoken}, shown)
			if got := readTodo(t, path); got != initial {
				t.Fatalf("file changed to %q", got)
			}
		})
	}
}

func TestTodoRemoveDeletesTheLine(t *testing.T) {
	h, path := newTodoHarness(t, "- [ ] buy milk\n- [ ] call the vet\n")
	line := `Removed "call the vet". You have 1 thing on your list.`
	todoTurn(t, h, false, "Take the vet off.", todoBatch("action", "remove", "item", "vet"), []string{line}, line)
	if got := readTodo(t, path); got != "- [ ] buy milk\n" {
		t.Fatalf("file = %q", got)
	}
}

func TestTodoItemNotFound(t *testing.T) {
	const initial = "- [ ] buy milk\n"
	h, path := newTodoHarness(t, initial)
	line := "There's no number 4 on your list."
	todoTurn(t, h, false, "Number four is done.", todoBatch("action", "done", "item", float64(4)), []string{line}, line)
	line = `I couldn't find "bread" on your list.`
	todoTurn(t, h, false, "Bread is done.", todoBatch("action", "done", "item", "bread"), []string{line}, line)
	if got := readTodo(t, path); got != initial {
		t.Fatalf("file changed to %q", got)
	}
}

func TestTodoRefusalsChangeNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		round []api.ChatResponse
		line  string
	}{
		"add without text":  {todoBatch("action", "add"), todoNoTextLine},
		"done without item": {todoBatch("action", "done"), todoNoItemLine},
		"unknown action":    {todoBatch("action", "clear"), todoFailedLine},
		"beside a search": {batch(
			api.ToolCall{ID: "todo-1", Function: api.ToolCallFunction{Name: "todo", Arguments: todoBatch("action", "list")[0].Message.ToolCalls[0].Function.Arguments}},
			toolCall("web_search", "query", "milk"),
		), todoFailedLine},
	} {
		t.Run(name, func(t *testing.T) {
			h, path := newTodoHarness(t, "")
			var decided []events.RouteDecided
			events.Subscribe(h.p.Events, func(e events.RouteDecided) {
				if e.Kind == string(RouteTodo) && e.State == controlRefused {
					decided = append(decided, e)
				}
			})
			todoTurn(t, h, false, "Do something with my list.", tc.round, []string{tc.line}, tc.line)
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("a refused call wrote the list: %v", err)
			}
			if len(decided) != 1 {
				t.Fatalf("refusal events = %+v, want one", decided)
			}
		})
	}
}

func TestTodoOffOffersNoTool(t *testing.T) {
	h := newPersonaControlHarness(t)
	r := h.turn(false, "What's on my list?", replies(says("Nothing I can see.")))
	if r.err != nil || hasTool(r.tools[0], "todo") {
		t.Fatalf("err=%v tools=%v", r.err, r.tools)
	}
}

func says(text string) []api.ChatResponse {
	return []api.ChatResponse{{Message: api.Message{Role: "assistant", Content: text}, Done: true, DoneReason: "stop"}}
}

func TestTodoHostLineFollowsWhatThePersonaSaid(t *testing.T) {
	for _, voice := range []bool{false, true} {
		t.Run(fmt.Sprintf("voice=%t", voice), func(t *testing.T) {
			h, _ := newTodoHarness(t, "")
			call := todoBatch("action", "add", "text", "buy milk")[0].Message.ToolCalls
			round := []api.ChatResponse{
				{Message: api.Message{Role: "assistant", Content: "Sure. "}},
				{Message: api.Message{Role: "assistant", ToolCalls: call}},
				{Message: api.Message{Role: "assistant"}, Done: true, DoneReason: "stop"},
			}
			line := `Added "buy milk". You have 1 thing on your list.`
			todoTurn(t, h, voice, "Put milk on my list.", round, []string{"Sure.", line}, "Sure. "+line)
		})
	}
}

func TestTodoAfterTheTurnStoppedChangesNothing(t *testing.T) {
	h, path := newTodoHarness(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	call := &brain.Todo{Request: &brain.TodoRequest{Action: brain.TodoAdd, Text: "buy milk"}, Action: brain.TodoAdd}
	out := h.a.decideTodo(ctx, newTurnMetrics(), call)
	if out.Refusal != refusedNotLive || out.Line != "" || out.Notice != todoNotLiveNotice {
		t.Fatalf("outcome = %+v", out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a stopped turn wrote the list: %v", err)
	}
}

// The warm-up offers the tools the first turn does, so that turn's prompt is
// already read.
func TestTodoWarmupOffersTheTool(t *testing.T) {
	h, _ := newTodoHarness(t, "")
	h.p.StartWarmup(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	var warm []string
	for warm == nil {
		h.mu.Lock()
		if len(h.tools) > 0 {
			warm = h.tools[0]
		}
		h.mu.Unlock()
		if warm == nil && time.Now().After(deadline) {
			t.Fatal("no warm-up request")
		}
		time.Sleep(5 * time.Millisecond)
	}
	r := h.turn(false, "How is it going?", replies(says("Fine.")))
	if r.err != nil || !hasTool(warm, "todo") || strings.Join(warm, " ") != strings.Join(r.tools[0], " ") {
		t.Fatalf("warm-up tools %v, first turn %v (err %v)", warm, r.tools, r.err)
	}
}
