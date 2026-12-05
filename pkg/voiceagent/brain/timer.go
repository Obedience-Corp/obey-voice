package brain

import (
	"encoding/json"
	"strings"

	"github.com/ollama/ollama/api"
)

const timerToolName = "timer"

// TimerRoute is StreamResult.Route for a turn that ended at a timer call.
// StreamResult.Timer carries the call or its refusal.
const TimerRoute = "timer"

const timerDescription = `Set, list, edit or cancel the user's timers and reminders, and start or stop a stopwatch. Use it for every timer or reminder the user asks for: a timer exists only once this tool has set it, so never say one is set without calling it. action "set" needs exactly one of "in", a length such as "10m", "1h30m" or "2 hours", or "at", a local time such as "15:00", "3pm" or "tomorrow 9am"; give the user's own words, not a date you worked out. "label" is a few words saying what it is for. "prompt" is for something the user wants done when it comes due rather than only a reminder, such as "draw a cat" or "summarize the news": give the request in the user's words, and it is sent to you as a new request at that time. action "list" reads out the pending ones and any running stopwatch with its time so far; use it when the user asks how long a stopwatch has been going. action "cancel" takes "id", the timer's number or its label. action "edit" changes a pending timer or reminder in place, keeping its number: use it to move, rename, extend or shorten one, or change its prompt, rather than cancelling it and setting another. It takes "id" as cancel does, and only what changes: "in" or "at" as for set, "label", or "prompt". "in" counts from now, so to add 5 minutes to a timer with 10 left, give "15m". action "start_stopwatch" starts a stopwatch that counts up, for when the user wants to time something they are doing rather than be told when time is up; "label" says what it times. action "stop_stopwatch" stops one and says how long it ran; "id" is its number or label, and may be left out when only one is running. Call this tool alone and say nothing else; the host tells the user what happened.`

func timerTool() api.Tool {
	return api.Tool{Type: "function", Function: api.ToolFunction{
		Name:        timerToolName,
		Description: timerDescription,
		Parameters: api.ToolFunctionParameters{
			Type:     "object",
			Required: []string{"action"},
			Properties: orderedProps(map[string]api.ToolProperty{
				"action": {Type: api.PropertyType{"string"}, Enum: []any{"set", "list", "edit", "cancel", "start_stopwatch", "stop_stopwatch"}},
				"in":     {Type: api.PropertyType{"string"}},
				"at":     {Type: api.PropertyType{"string"}},
				"label":  {Type: api.PropertyType{"string"}},
				"prompt": {Type: api.PropertyType{"string"}},
				"id":     {Type: api.PropertyType{"string"}},
			}),
		},
	}}
}

// TimerAction is what a timer call asks for.
type TimerAction string

const (
	TimerSet    TimerAction = "set"
	TimerList   TimerAction = "list"
	TimerCancel TimerAction = "cancel"
	// TimerEdit changes the timer ID names: its due time (one of In and At),
	// Label or Prompt, whichever are given.
	TimerEdit TimerAction = "edit"
	// StopwatchStart starts a stopwatch; StopwatchStop stops one and says
	// how long it ran.
	StopwatchStart TimerAction = "start_stopwatch"
	StopwatchStop  TimerAction = "stop_stopwatch"
)

// TimerRequest is one decoded timer call, its fields as the model wrote them.
// A set has exactly one of In and At; Prompt is what to run when it is due.
// An edit names its timer by ID, as a cancel does, and has at most one of
// In and At.
// A stopwatch start takes Label, and a stop takes ID.
type TimerRequest struct {
	Action TimerAction
	In     string
	At     string
	Label  string
	Prompt string
	ID     string
}

// TimerRefusal is why a timer batch was not decoded into a request.
type TimerRefusal string

const (
	// TimerNotOffered: the request that returned the call did not offer the
	// tool.
	TimerNotOffered TimerRefusal = "not_offered"
	// TimerIncomplete: the response failed, stopped early, or was cut at its
	// output limit.
	TimerIncomplete TimerRefusal = "incomplete"
	// TimerMalformed: a field is missing, of the wrong type or unknown, a set
	// does not have exactly one of in and at, or an edit has both.
	TimerMalformed TimerRefusal = "malformed"
	// TimerNotAlone: the batch holds another tool call or a second, different
	// timer call. A batch that also calls job_control is settled as the job
	// control instead.
	TimerNotAlone TimerRefusal = "not_alone"
)

// TimerCall is a live turn that ended at a timer call: the request, or why
// there is none. Nothing in the batch ran. Spoken is what the model's last
// round said before the call.
type TimerCall struct {
	Request *TimerRequest
	Refusal TimerRefusal
	Spoken  string
}

// offersTimer reports whether a turn's tools include timer: the host keeps
// timers for this turn, the configuration turns the tool on, and it is a
// live direct turn answering a person.
func (o *OllamaBrain) offersTimer(opts StreamOptions) bool {
	return opts.Timers && o.catchesTimer() && opts.ToolsEnabled && o.answersLive(opts) &&
		opts.Control == nil && !opts.OmitTurnInstruction && !opts.RetryInput
}

// catchesTimer reports whether a timer call ends the turn instead of running
// as a tool: wherever the configuration turns the tool on, except a worker.
func (o *OllamaBrain) catchesTimer() bool {
	return o.cfg != nil && o.cfg.VoiceTimers && !o.cfg.IsWorker
}

// hostTool is the host-handled tool a batch calls, which ends the turn:
// job_control first, then timer where the configuration catches it.
func (o *OllamaBrain) hostTool(calls []api.ToolCall) string {
	if callsTool(calls, jobControlToolName) {
		return jobControlToolName
	}
	if o.catchesTimer() && callsTool(calls, timerToolName) {
		return timerToolName
	}
	return ""
}

// decodeTimer reads a tool batch holding a timer call. offered and complete
// describe the request and response that returned it.
func decodeTimer(calls []api.ToolCall, offered, complete bool, spoken string) TimerCall {
	refuse := func(r TimerRefusal) TimerCall { return TimerCall{Refusal: r, Spoken: spoken} }
	if !offered {
		return refuse(TimerNotOffered)
	}
	if !complete {
		return refuse(TimerIncomplete)
	}
	var found []map[string]any
	seen := map[string]bool{}
	for _, call := range calls {
		if strings.TrimSpace(call.Function.Name) != timerToolName {
			return refuse(TimerNotAlone)
		}
		args := call.Function.Arguments.ToMap()
		key, err := json.Marshal(args)
		if err != nil {
			return refuse(TimerMalformed)
		}
		if !seen[string(key)] {
			seen[string(key)] = true
			found = append(found, args)
		}
	}
	if len(found) != 1 {
		return refuse(TimerNotAlone)
	}
	req, ok := decodeTimerArgs(found[0])
	if !ok {
		return refuse(TimerMalformed)
	}
	return TimerCall{Request: req, Spoken: spoken}
}

func decodeTimerArgs(args map[string]any) (*TimerRequest, bool) {
	fields := map[string]string{}
	for key, raw := range args {
		switch key {
		case "action", "in", "at", "label", "prompt", "id":
		default:
			return nil, false
		}
		if raw == nil {
			continue
		}
		text, ok := raw.(string)
		if !ok {
			return nil, false
		}
		fields[key] = strings.TrimSpace(text)
	}
	req := &TimerRequest{Action: TimerAction(fields["action"])}
	switch req.Action {
	case TimerSet:
		req.In, req.At, req.Label, req.Prompt = fields["in"], fields["at"], fields["label"], fields["prompt"]
		if (req.In == "") == (req.At == "") {
			return nil, false
		}
	case TimerEdit:
		req.ID, req.In, req.At, req.Label, req.Prompt = fields["id"], fields["in"], fields["at"], fields["label"], fields["prompt"]
		if req.In != "" && req.At != "" {
			return nil, false
		}
	case TimerList:
	case TimerCancel, StopwatchStop:
		req.ID = fields["id"]
	case StopwatchStart:
		req.Label = fields["label"]
	default:
		return nil, false
	}
	return req, true
}
