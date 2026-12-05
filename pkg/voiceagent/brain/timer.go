package brain

import (
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/ollama/ollama/api"
)

const timerToolName = "timer"

// TimerRoute is StreamResult.Route for a turn that ended at a timer call.
// StreamResult.Timer carries the call or its refusal.
const TimerRoute = "timer"

const timerDescription = `Set, list, edit or cancel the user's timers and reminders, and start or stop a stopwatch. Use it for every timer or reminder the user asks for: a timer exists only once this tool has set it, so never say one is set without calling it. action "set" needs exactly one of "in", a length such as "10m", "1h30m" or "2 hours", or "at", a local time such as "15:00", "3pm" or "tomorrow 9am"; give the user's own words, not a date you worked out. "label" is a few words saying what it is for. "prompt" is for something the user wants done when it comes due rather than only a reminder, such as "draw a cat" or "summarize the news": give the request in the user's words, and it is sent to you as a new request at that time. To repeat, give set "every", a length such as "15m"; it first goes off one "every" from now, or at "in" or "at" if given, and ends at "until", a time, after "for", a length such as "5 hours", or after "count" times; give at most one of those. A repeating timer is one timer: its prompt is sent to you each time, so for "every 15 minutes for 5 hours" set one with every and for, never a prompt that sets the next timer. To set several different timers at once, give set "timers", a list of objects with the same fields. action "list" reads out the pending ones and any running stopwatch with its time so far; use it when the user asks how long a stopwatch has been going. action "cancel" takes "id", the timer's number or its label, or "ids", a list of them; cancelling a repeating timer stops all of it. action "edit" changes a pending timer or reminder in place, keeping its number: use it to move, rename, extend or shorten one, or change its prompt, rather than cancelling it and setting another. It takes "id" as cancel does, and only what changes: "in" or "at" as for set, "label", or "prompt". "in" counts from now, so to add 5 minutes to a timer with 10 left, give "15m". Editing a repeating timer's time moves its next time, and the rest follow from it; edit cannot change how it repeats, so cancel and set it again for that. action "start_stopwatch" starts a stopwatch that counts up, for when the user wants to time something they are doing rather than be told when time is up; "label" says what it times. action "stop_stopwatch" stops one and says how long it ran; "id" is its number or label, and may be left out when only one is running. Several timer calls in one reply are fine and are carried out in order, but call no other tool beside them, and say nothing else; the host tells the user what happened.`

func timerTool() api.Tool {
	str := api.ToolProperty{Type: api.PropertyType{"string"}}
	count := api.ToolProperty{Type: api.PropertyType{"integer"}}
	one := orderedProps(map[string]api.ToolProperty{
		"in": str, "at": str, "label": str, "prompt": str, "every": str, "until": str, "for": str, "count": count,
	})
	return api.Tool{Type: "function", Function: api.ToolFunction{
		Name:        timerToolName,
		Description: timerDescription,
		Parameters: api.ToolFunctionParameters{
			Type:     "object",
			Required: []string{"action"},
			Properties: orderedProps(map[string]api.ToolProperty{
				"action": {Type: api.PropertyType{"string"}, Enum: []any{"set", "list", "edit", "cancel", "start_stopwatch", "stop_stopwatch"}},
				"in":     str,
				"at":     str,
				"label":  str,
				"prompt": str,
				"id":     str,
				"every":  str,
				"until":  str,
				"for":    str,
				"count":  count,
				"timers": {Type: api.PropertyType{"array"}, Items: api.ToolProperty{Type: api.PropertyType{"object"}, Properties: one}},
				"ids":    {Type: api.PropertyType{"array"}, Items: str},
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
	// TimerSteps is several timer calls in one response that are not all
	// sets or all cancels: Steps holds each, to be settled in order. The
	// model never names it.
	TimerSteps TimerAction = "steps"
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
	// Every repeats a set: a length such as "15m". It ends at Until, a time,
	// after For, a length, or after Count times, at most one of them.
	Every string
	Until string
	For   string
	Count int
	// Batch is the timers a set asking for several sets, each a set of its
	// own. IDs is the timers a cancel naming several cancels.
	Batch []TimerRequest
	IDs   []string
	Steps []TimerRequest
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
	// does not have exactly one of in and at, or an edit has both or asks to
	// change how a timer repeats.
	TimerMalformed TimerRefusal = "malformed"
	// TimerNotAlone: the batch holds another tool call beside the timer
	// calls. A timer call ends the turn, so the other call could not run. A batch that also calls job_control is settled as the job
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
	if len(found) == 0 {
		return refuse(TimerNotAlone)
	}
	reqs := make([]*TimerRequest, len(found))
	for i, args := range found {
		req, ok := decodeTimerArgs(args)
		if !ok {
			return refuse(TimerMalformed)
		}
		reqs[i] = req
	}
	if len(reqs) == 1 {
		return TimerCall{Request: reqs[0], Spoken: spoken}
	}
	if merged, ok := mergeTimerRequests(reqs); ok {
		return TimerCall{Request: merged, Spoken: spoken}
	}
	steps := &TimerRequest{Action: TimerSteps}
	for _, req := range reqs {
		steps.Steps = append(steps.Steps, *req)
	}
	return TimerCall{Request: steps, Spoken: spoken}
}

// mergeTimerRequests joins several timer calls in one batch into one request:
// all sets become one set of several, all cancels one cancel of several. Any
// other mix is not merged; it is settled a call at a time.
func mergeTimerRequests(reqs []*TimerRequest) (*TimerRequest, bool) {
	merged := &TimerRequest{Action: reqs[0].Action}
	for _, req := range reqs {
		if req.Action != merged.Action {
			return nil, false
		}
		switch req.Action {
		case TimerSet:
			if len(req.Batch) > 0 {
				merged.Batch = append(merged.Batch, req.Batch...)
			} else {
				merged.Batch = append(merged.Batch, *req)
			}
		case TimerCancel:
			for _, id := range append([]string{req.ID}, req.IDs...) {
				if id != "" && !slices.Contains(merged.IDs, id) {
					merged.IDs = append(merged.IDs, id)
				}
			}
			if req.ID == "" && len(req.IDs) == 0 {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	if merged.Action == TimerCancel && len(merged.IDs) == 1 {
		merged.ID, merged.IDs = merged.IDs[0], nil
	}
	return merged, true
}

func decodeTimerArgs(args map[string]any) (*TimerRequest, bool) {
	action, _ := args["action"].(string)
	req := &TimerRequest{Action: TimerAction(strings.TrimSpace(action))}
	switch req.Action {
	case TimerSet:
		if raw, ok := args["timers"]; ok && raw != nil {
			items, ok := raw.([]any)
			if !ok || len(items) == 0 {
				return nil, false
			}
			rest := maps.Clone(args)
			delete(rest, "timers")
			for _, item := range items {
				obj, ok := item.(map[string]any)
				if !ok {
					return nil, false
				}
				one := maps.Clone(rest)
				maps.Copy(one, obj)
				one["action"] = string(TimerSet)
				decoded, ok := decodeTimerArgs(one)
				if !ok {
					return nil, false
				}
				req.Batch = append(req.Batch, *decoded)
			}
			if len(req.Batch) == 1 {
				return &req.Batch[0], true
			}
			return req, true
		}
	case TimerCancel:
		if raw, ok := args["ids"]; ok && raw != nil {
			items, ok := raw.([]any)
			if !ok {
				return nil, false
			}
			for _, item := range items {
				id, ok := item.(string)
				if !ok {
					return nil, false
				}
				if id = strings.TrimSpace(id); id != "" && !slices.Contains(req.IDs, id) {
					req.IDs = append(req.IDs, id)
				}
			}
		}
	}
	fields := map[string]string{}
	for key, raw := range args {
		switch key {
		case "action", "in", "at", "label", "prompt", "id", "every", "until", "for":
		case "count":
			if n, ok := timerCount(raw); ok {
				req.Count = n
				continue
			}
			return nil, false
		case "timers", "ids":
			continue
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
	switch req.Action {
	case TimerSet:
		req.In, req.At, req.Label, req.Prompt = fields["in"], fields["at"], fields["label"], fields["prompt"]
		req.Every, req.Until, req.For = fields["every"], fields["until"], fields["for"]
		if req.In != "" && req.At != "" || req.In == "" && req.At == "" && req.Every == "" {
			return nil, false
		}
		ends := 0
		for _, set := range []bool{req.Until != "", req.For != "", req.Count > 0} {
			if set {
				ends++
			}
		}
		if ends > 1 || ends == 1 && req.Every == "" {
			return nil, false
		}
	case TimerEdit:
		req.ID, req.In, req.At, req.Label, req.Prompt = fields["id"], fields["in"], fields["at"], fields["label"], fields["prompt"]
		if req.In != "" && req.At != "" || fields["every"] != "" || fields["until"] != "" || fields["for"] != "" || req.Count > 0 {
			return nil, false
		}
	case TimerList:
	case TimerCancel:
		if id := fields["id"]; id != "" && !slices.Contains(req.IDs, id) {
			req.IDs = append([]string{id}, req.IDs...)
		}
		if len(req.IDs) == 1 {
			req.ID, req.IDs = req.IDs[0], nil
		}
	case StopwatchStop:
		req.ID = fields["id"]
	case StopwatchStart:
		req.Label = fields["label"]
	default:
		return nil, false
	}
	return req, true
}

// timerCount reads count as a whole number, written as a number or in
// digits; nil is no count.
func timerCount(raw any) (int, bool) {
	switch v := raw.(type) {
	case nil:
		return 0, true
	case float64:
		if v >= 1 && v == math.Trunc(v) && v <= math.MaxInt32 {
			return int(v), true
		}
	case string:
		v = strings.TrimSpace(v)
		if v == "" {
			return 0, true
		}
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			return n, true
		}
	}
	return 0, false
}
