package brain

import (
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/todos"
)

const todoToolName = "todo"

const todoDescription = `Your own working checklist for this conversation, for work with several steps. action "add" puts "text" on it. action "start" marks "item" as the one you are working on now. action "done" ticks "item" off, and "remove" deletes it. "item" is the item's number or its words. It returns the updated list; then carry on with your answer. It is not the user's errand list.`

func todoTool() api.Tool {
	return api.Tool{Type: "function", Function: api.ToolFunction{
		Name:        todoToolName,
		Description: todoDescription,
		Parameters: api.ToolFunctionParameters{
			Type:     "object",
			Required: []string{"action"},
			Properties: orderedProps(map[string]api.ToolProperty{
				"action": {Type: api.PropertyType{"string"}, Enum: []any{"add", "start", "done", "remove"}},
				"text":   {Type: api.PropertyType{"string"}, Description: "The item, for add."},
				"item":   {Type: api.PropertyType{"string"}, Description: "Number or words of the item, for start, done and remove."},
			}),
		},
	}}
}

// TodoList is the working list of the persona answering a turn, which the
// host keeps for the conversation session.
type TodoList interface {
	Items() []todos.Item
	Apply(action todos.Action, text, item string) ([]todos.Item, error)
}

// offersTodo reports whether a turn's tools include todo: the host keeps a
// list for the persona, the configuration turns the tool on, and it is a live
// direct turn answering a person.
func (o *OllamaBrain) offersTodo(opts StreamOptions) bool {
	return todoOffered(o.cfg, opts) && o.answersLive(opts)
}

func todoOffered(cfg *config.Config, opts StreamOptions) bool {
	return opts.Todos != nil && cfg != nil && cfg.VoiceTodos && !cfg.IsWorker && !cfg.CustomAgent && opts.ToolsEnabled &&
		opts.effectiveRouterPolicy() == RouterToolsDirect
}

// todoListLine shows the persona its list beside the newest input, when it
// has one. It stays out of the system prompt so that prompt is unchanged
// from turn to turn.
func todoListLine(cfg *config.Config, opts StreamOptions) string {
	if !todoOffered(cfg, opts) || opts.Background || opts.AgentContinuation || opts.TransientHistory ||
		opts.OmitTurnInstruction || opts.Discussion != nil {
		return ""
	}
	items := opts.Todos.Items()
	if len(items) == 0 {
		return ""
	}
	return "\n\n" + systemPrompt(cfg, "todo-list", map[string]string{"todo_list": todos.Format(items)})
}

// runTodo applies one todo call and returns the list for the model.
func runTodo(list TodoList, args map[string]any) (string, error) {
	action, _ := args["action"].(string)
	text, _ := args["text"].(string)
	item, ok := todoItemArg(args["item"])
	if !ok {
		return "", errors.New(`"item" must be a number or words`)
	}
	items, err := list.Apply(todos.Action(strings.ToLower(strings.TrimSpace(action))), text, item)
	var saveErr *todos.SaveError
	if err != nil && !errors.As(err, &saveErr) {
		return "", err
	}
	if len(items) == 0 {
		return "Your list is empty.", nil
	}
	return "Your list:\n" + todos.Format(items), nil
}

// todoItemArg reads item as words, or as a whole number a model sent without
// quotes. A missing item is empty.
func todoItemArg(raw any) (string, bool) {
	switch v := raw.(type) {
	case nil:
		return "", true
	case string:
		return v, true
	case float64:
		if v == math.Trunc(v) && !math.IsInf(v, 0) {
			return strconv.FormatInt(int64(v), 10), true
		}
	case int:
		return strconv.Itoa(v), true
	case int64:
		return strconv.FormatInt(v, 10), true
	}
	return "", false
}

// withoutTodoCalls is the calls of a round other than todo, timer,
// record_meeting and play_audio, which the host carries out itself, and so
// never decide a hand-off.
func withoutTodoCalls(calls []api.ToolCall) []api.ToolCall {
	out := make([]api.ToolCall, 0, len(calls))
	for _, call := range calls {
		switch strings.TrimSpace(call.Function.Name) {
		case todoToolName, timerToolName, recordMeetingToolName, playAudioToolName:
		default:
			out = append(out, call)
		}
	}
	return out
}
