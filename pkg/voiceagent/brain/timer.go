package brain

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/ollama/ollama/api"
)

const timerToolName = "timer"

const timerDescription = `Set, list, edit or cancel the user's timers and reminders, and start or stop a stopwatch. Use it for every timer or reminder the user asks for: a timer exists only once this tool has set it, so never say one is set without calling it. action "set" needs exactly one of "in", a length such as "10m", "1h30m" or "2 hours", or "at", a local time such as "15:00", "3pm" or "tomorrow 9am"; give the user's own words, not a date you worked out. "label" is a few words saying what it is for. "prompt" is for something the user wants done when it comes due rather than only a reminder, such as "draw a cat" or "summarize the news": give the request in the user's words, and it is sent to you as a new request at that time. To repeat, give set "every", a length such as "15m"; it first goes off one "every" from now, or at "in" or "at" if given, and ends at "until", a time, after "for", a length such as "5 hours", or after "count" times; give at most one of those. A repeating timer is one timer: its prompt is sent to you each time, so for "every 15 minutes for 5 hours" set one with every and for, never a prompt that sets the next timer. To set several different timers at once, give set "timers", a list of objects with the same fields. action "list" reads out the pending ones and any running stopwatch with its time so far; use it when the user asks how long a stopwatch has been going. action "cancel" takes "id", the timer's number or its label, or "ids", a list of them; cancelling a repeating timer stops all of it. action "edit" changes a pending timer or reminder in place, keeping its number: use it to move, rename, extend or shorten one, or change its prompt, rather than cancelling it and setting another. It takes "id" as cancel does, and only what changes: "in" or "at" as for set, "label", or "prompt". "in" counts from now, so to add 5 minutes to a timer with 10 left, give "15m". Editing a repeating timer's time moves its next time, and the rest follow from it; edit cannot change how it repeats, so cancel and set it again for that. action "start_stopwatch" starts a stopwatch that counts up, for when the user wants to time something they are doing rather than be told when time is up; "label" says what it times. action "stop_stopwatch" stops one and says how long it ran; "id" is its number or label, and may be left out when only one is running. Each call returns what it did; then call it again if more is needed, or tell the user briefly what was set or changed.`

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
}

// TimerKeeper carries out timer calls for a turn: the host's timers.
// Settle does what req asks and returns the result the model reads, and the
// line a person is told when the model then says nothing.
type TimerKeeper interface {
	Settle(ctx context.Context, req *TimerRequest) (result, line string)
}

// maxTimerCallsPerTurn bounds how many timer calls one turn may make, so a
// model that keeps setting timers one at a time stops. A list or a repeat
// sets many in one call.
const maxTimerCallsPerTurn = 30

// offersTimer reports whether a turn's tools include timer: the host keeps
// timers for this turn, the configuration turns the tool on, and it is a
// live direct turn answering a person.
func (o *OllamaBrain) offersTimer(opts StreamOptions) bool {
	return opts.Timers && o.cfg != nil && o.cfg.VoiceTimers && !o.cfg.IsWorker && opts.ToolsEnabled && o.answersLive(opts) &&
		opts.Control == nil && !opts.OmitTurnInstruction && !opts.RetryInput
}

// hostTool is the host-handled tool a batch calls, which ends the turn.
func (o *OllamaBrain) hostTool(calls []api.ToolCall) string {
	if !customAgent(o.cfg) && callsTool(calls, jobControlToolName) {
		return jobControlToolName
	}
	return ""
}

// runTimer carries out one timer call in the turn's tool round.
func (s *toolSession) runTimer(ctx context.Context, args map[string]any) (string, error) {
	if s.timers == nil {
		return "", errors.New("timer is not available in this turn")
	}
	s.timerCalls++
	if s.timerCalls > maxTimerCallsPerTurn {
		return "", fmt.Errorf("no more than %d timer calls in one turn; set the rest in one call with \"timers\" or \"every\", or tell the user what was set", maxTimerCallsPerTurn)
	}
	req, err := decodeTimerArgs(args)
	if err != nil {
		return "", err
	}
	result, line := s.timers.Settle(ctx, req)
	if line != "" {
		s.timerLines = append(s.timerLines, line)
	}
	return result, nil
}

// decodeTimerArgs reads one timer call. Its error says what is wrong, for
// the model to put right.
func decodeTimerArgs(args map[string]any) (*TimerRequest, error) {
	action, _ := args["action"].(string)
	req := &TimerRequest{Action: TimerAction(strings.TrimSpace(action))}
	switch req.Action {
	case TimerSet:
		if raw, ok := args["timers"]; ok && raw != nil {
			items, ok := raw.([]any)
			if !ok || len(items) == 0 {
				return nil, errors.New(`"timers" must be a list of timer objects`)
			}
			rest := maps.Clone(args)
			delete(rest, "timers")
			for _, item := range items {
				obj, ok := item.(map[string]any)
				if !ok {
					return nil, errors.New(`each of "timers" must be an object`)
				}
				one := maps.Clone(rest)
				maps.Copy(one, obj)
				one["action"] = string(TimerSet)
				decoded, err := decodeTimerArgs(one)
				if err != nil {
					return nil, fmt.Errorf("timer %d of the list: %w", len(req.Batch)+1, err)
				}
				req.Batch = append(req.Batch, *decoded)
			}
			if len(req.Batch) == 1 {
				return &req.Batch[0], nil
			}
			return req, nil
		}
	case TimerCancel:
		if raw, ok := args["ids"]; ok && raw != nil {
			items, ok := raw.([]any)
			if !ok {
				return nil, errors.New(`"ids" must be a list of numbers or labels, as text`)
			}
			for _, item := range items {
				id, ok := item.(string)
				if !ok {
					return nil, errors.New(`"ids" must be a list of numbers or labels, as text`)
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
			return nil, errors.New(`"count" must be a whole number of 1 or more`)
		case "timers", "ids":
			continue
		default:
			return nil, fmt.Errorf("unknown field %q", key)
		}
		if raw == nil {
			continue
		}
		text, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%q must be text", key)
		}
		fields[key] = strings.TrimSpace(text)
	}
	switch req.Action {
	case TimerSet:
		req.In, req.At, req.Label, req.Prompt = fields["in"], fields["at"], fields["label"], fields["prompt"]
		req.Every, req.Until, req.For = fields["every"], fields["until"], fields["for"]
		if req.In != "" && req.At != "" {
			return nil, errors.New(`set takes "in" or "at", not both`)
		}
		if req.In == "" && req.At == "" && req.Every == "" {
			return nil, errors.New(`set needs "in", "at" or "every"`)
		}
		ends := 0
		for _, set := range []bool{req.Until != "", req.For != "", req.Count > 0} {
			if set {
				ends++
			}
		}
		if ends > 1 {
			return nil, errors.New(`give at most one of "until", "for" and "count"`)
		}
		if ends == 1 && req.Every == "" {
			return nil, errors.New(`"until", "for" and "count" end a repeat, so they need "every"`)
		}
	case TimerEdit:
		req.ID, req.In, req.At, req.Label, req.Prompt = fields["id"], fields["in"], fields["at"], fields["label"], fields["prompt"]
		if req.In != "" && req.At != "" {
			return nil, errors.New(`edit takes "in" or "at", not both`)
		}
		if fields["every"] != "" || fields["until"] != "" || fields["for"] != "" || req.Count > 0 {
			return nil, errors.New("edit cannot change how a timer repeats; cancel it and set it again")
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
	case "":
		return nil, errors.New(`"action" is missing`)
	default:
		return nil, fmt.Errorf("unknown action %q", req.Action)
	}
	return req, nil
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
	case int:
		if v >= 1 {
			return v, true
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
