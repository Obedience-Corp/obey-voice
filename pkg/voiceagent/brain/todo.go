package brain

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/ollama/ollama/api"
)

const todoToolName = "todo"

// TodoRoute is StreamResult.Route for a turn that ended at a todo call.
// StreamResult.Todo carries the call or its refusal.
const TodoRoute = "todo"

const todoDescription = `The user's todo list. action "add" puts "text" on the list. action "list" reads the list out. action "done" ticks off "item" and action "remove" deletes it; "item" is the number the list showed or the item's words. Call this tool alone and say nothing else; the host tells the user what happened.`

func todoTool() api.Tool {
	return api.Tool{Type: "function", Function: api.ToolFunction{
		Name:        todoToolName,
		Description: todoDescription,
		Parameters: api.ToolFunctionParameters{
			Type:     "object",
			Required: []string{"action"},
			Properties: orderedProps(map[string]api.ToolProperty{
				"action": {Type: api.PropertyType{"string"}, Enum: []any{"add", "list", "done", "remove"}},
				"text":   {Type: api.PropertyType{"string"}, Description: "What to add, for add."},
				"item":   {Type: api.PropertyType{"string"}, Description: "Number or words of the item, for done and remove."},
			}),
		},
	}}
}

// TodoAction is what a todo call asks of the list.
type TodoAction string

const (
	TodoAdd    TodoAction = "add"
	TodoList   TodoAction = "list"
	TodoDone   TodoAction = "done"
	TodoRemove TodoAction = "remove"
)

// TodoRequest is one decoded todo call: Text for add, Item for done and
// remove.
type TodoRequest struct {
	Action TodoAction
	Text   string
	Item   string
}

// TodoRefusal is why a todo batch was not decoded into a request.
type TodoRefusal string

const (
	// TodoNotOffered: the request that returned the call did not offer the
	// tool.
	TodoNotOffered TodoRefusal = "not_offered"
	// TodoIncomplete: the response failed, stopped early, or was cut at its
	// output limit.
	TodoIncomplete TodoRefusal = "incomplete"
	// TodoNotAlone: the batch holds another tool call beside the todo call.
	TodoNotAlone TodoRefusal = "not_alone"
	// TodoMalformed: a field is of the wrong type or unknown, or the action is
	// not one of the four.
	TodoMalformed TodoRefusal = "malformed"
	// TodoMissing: add has no text, or done or remove has no item.
	TodoMissing TodoRefusal = "missing"
)

// Todo is a live turn that ended at a todo call: the request, or why there is
// none. Nothing in the batch ran. Action is the action asked for, when it
// could be read, so a refusal can say what was missing. Spoken is the text
// the model's last round sent before the call.
type Todo struct {
	Request *TodoRequest
	Refusal TodoRefusal
	Action  TodoAction
	Spoken  string
}

// offersTodo reports whether a turn's tools include todo, on the same terms
// as job_control: the host can settle a call from this turn, the
// configuration turns the tool on, and it is a live direct turn answering a
// person.
func (o *OllamaBrain) offersTodo(opts StreamOptions) bool {
	return opts.Todo && o.catchesTodo() && opts.ToolsEnabled && o.answersLive(opts) &&
		opts.Control == nil && !opts.OmitTurnInstruction && !opts.RetryInput
}

// catchesTodo reports whether a todo call ends the turn instead of running
// as a tool: wherever the configuration turns the tool on, except a worker.
func (o *OllamaBrain) catchesTodo() bool {
	return o.cfg != nil && o.cfg.VoiceTodos && !o.cfg.IsWorker
}

// decodeTodo reads a tool batch holding a todo call. offered and complete
// describe the request and response that returned it. Repeats of the same
// call count once; any other call refuses the batch.
func decodeTodo(calls []api.ToolCall, offered, complete bool, spoken string) Todo {
	refuse := func(r TodoRefusal, action TodoAction) Todo { return Todo{Refusal: r, Action: action, Spoken: spoken} }
	if !offered {
		return refuse(TodoNotOffered, "")
	}
	if !complete {
		return refuse(TodoIncomplete, "")
	}
	var args map[string]any
	seen := map[string]bool{}
	for _, call := range calls {
		if strings.TrimSpace(call.Function.Name) != todoToolName {
			return refuse(TodoNotAlone, "")
		}
		a := call.Function.Arguments.ToMap()
		key, err := json.Marshal(a)
		if err != nil {
			return refuse(TodoMalformed, "")
		}
		if !seen[string(key)] {
			seen[string(key)] = true
			args = a
		}
	}
	if len(seen) != 1 {
		return refuse(TodoNotAlone, "")
	}
	req, refusal := decodeTodoArgs(args)
	if refusal != "" {
		action := TodoAction("")
		if req != nil {
			action = req.Action
		}
		return refuse(refusal, action)
	}
	return Todo{Request: req, Action: req.Action, Spoken: spoken}
}

func decodeTodoArgs(args map[string]any) (*TodoRequest, TodoRefusal) {
	for key := range args {
		if key != "action" && key != "text" && key != "item" {
			return nil, TodoMalformed
		}
	}
	action, ok := args["action"].(string)
	if !ok {
		return nil, TodoMalformed
	}
	req := &TodoRequest{Action: TodoAction(strings.ToLower(strings.TrimSpace(action)))}
	switch req.Action {
	case TodoAdd, TodoList, TodoDone, TodoRemove:
	default:
		return nil, TodoMalformed
	}
	if raw, ok := args["text"]; ok {
		if req.Text, ok = raw.(string); !ok {
			return nil, TodoMalformed
		}
	}
	if raw, ok := args["item"]; ok {
		if req.Item, ok = todoItemArg(raw); !ok {
			return nil, TodoMalformed
		}
	}
	req.Text, req.Item = strings.TrimSpace(req.Text), strings.TrimSpace(req.Item)
	switch req.Action {
	case TodoAdd:
		req.Item = ""
		if req.Text == "" {
			return req, TodoMissing
		}
	case TodoDone, TodoRemove:
		req.Text = ""
		if req.Item == "" {
			return req, TodoMissing
		}
	default:
		req.Text, req.Item = "", ""
	}
	return req, ""
}

// todoItemArg reads item as a string, or as a whole number a model sent
// without quotes.
func todoItemArg(raw any) (string, bool) {
	switch v := raw.(type) {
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
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return strconv.FormatInt(n, 10), true
		}
	}
	return "", false
}

// hostTool is the host-handled tool a batch calls, which ends the turn:
// job_control first, then todo where the configuration catches it.
func (o *OllamaBrain) hostTool(calls []api.ToolCall) string {
	if callsTool(calls, jobControlToolName) {
		return jobControlToolName
	}
	if o.catchesTodo() && callsTool(calls, todoToolName) {
		return todoToolName
	}
	return ""
}
