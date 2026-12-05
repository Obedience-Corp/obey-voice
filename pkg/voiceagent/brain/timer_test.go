package brain

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
)

// liveTimers is what the host gives a live direct turn it keeps timers for.
var liveTimers = StreamOptions{ToolsEnabled: true, RouterToolsPolicy: RouterToolsDirect, BackgroundWorker: true, Timers: true}

func timerCall(args map[string]any) api.ToolCall {
	return api.ToolCall{ID: "timer-1", Function: api.ToolCallFunction{Name: timerToolName, Arguments: mustArgs(args)}}
}

func timerModel(t *testing.T, rounds ...[]api.ChatResponse) (*OllamaBrain, func() []api.ChatRequest) {
	t.Helper()
	o, sent := controlModel(t, rounds...)
	o.cfg.VoiceJobControl = false
	o.cfg.VoiceTimers = true
	return o, sent
}

// endedAtTimer asserts the turn ended at the timer batch: nothing ran and no
// further request was sent.
func endedAtTimer(t *testing.T, o *OllamaBrain, turn routedTurn, sent []api.ChatRequest, requests int) *TimerCall {
	t.Helper()
	if turn.result.Route != TimerRoute || turn.result.Timer == nil {
		t.Fatalf("turn did not end at the timer: %+v", turn.result)
	}
	if len(sent) != requests {
		t.Fatalf("requests = %d, want %d", len(sent), requests)
	}
	if len(turn.tools) != 0 {
		t.Fatalf("tools ran: %+v", turn.tools)
	}
	for _, m := range o.history {
		for _, call := range m.ToolCalls {
			if call.Function.Name == timerToolName {
				t.Fatalf("the timer batch was written to history: %+v", m)
			}
		}
	}
	return turn.result.Timer
}

func TestTimerIsOfferedOnlyOnLiveDirectTurnsAnsweringAPerson(t *testing.T) {
	o, _ := timerModel(t)
	off, _ := timerModel(t)
	off.cfg.VoiceTimers = false
	worker, _ := timerModel(t)
	worker.cfg.IsWorker = true
	with := func(f func(*StreamOptions)) StreamOptions {
		opts := liveTimers
		f(&opts)
		return opts
	}
	for name, tc := range map[string]struct {
		brain *OllamaBrain
		opts  StreamOptions
		want  bool
	}{
		"live direct":       {o, liveTimers, true},
		"option off":        {off, liveTimers, false},
		"host keeps none":   {o, with(func(s *StreamOptions) { s.Timers = false }), false},
		"worker":            {worker, liveTimers, false},
		"worker budget":     {o, with(func(s *StreamOptions) { s.WorkerBudget = &WorkerBudget{} }), false},
		"worker control":    {o, with(func(s *StreamOptions) { s.Control = NewWorkerControl(nil) }), false},
		"background":        {o, with(func(s *StreamOptions) { s.Background = true }), false},
		"continuation":      {o, with(func(s *StreamOptions) { s.AgentContinuation = true }), false},
		"discussion":        {o, with(func(s *StreamOptions) { s.Discussion = &discussion.Directive{} }), false},
		"transient":         {o, with(func(s *StreamOptions) { s.TransientHistory = true }), false},
		"summary":           {o, with(func(s *StreamOptions) { s.OmitTurnInstruction = true }), false},
		"retry":             {o, with(func(s *StreamOptions) { s.RetryInput = true }), false},
		"tools off":         {o, with(func(s *StreamOptions) { s.ToolsEnabled = false }), false},
		"route only":        {o, with(func(s *StreamOptions) { s.RouterToolsPolicy = RouterToolsRouteOnly }), false},
		"with job control":  {o, with(func(s *StreamOptions) { s.JobControl = true }), true},
		"blocking turn off": {o, with(func(s *StreamOptions) { s.Timers = false; s.JobControl = false }), false},
	} {
		if got := hasTool(tc.brain.turnToolSession(t.Context(), tc.opts).tools(), timerToolName); got != tc.want {
			t.Errorf("%s: timer offered = %t", name, got)
		}
	}
}

// The tool follows job_control and comes before start_background_work, so
// the request prefix does not move.
func TestTimerHasAFixedPlaceInTheLiveRequest(t *testing.T) {
	o, sent := timerModel(t, says("Fine."))
	o.cfg.VoiceJobControl = true
	opts := liveTimers
	opts.JobControl = true
	runRoutedTurn(t, o, "How is it going?", opts)
	var names []string
	for _, tool := range sent()[0].Tools {
		names = append(names, tool.Function.Name)
	}
	want := "list_files read_file write_file run_command web_search fetch_url view_image generate_image job_control timer start_background_work"
	if got := strings.Join(names, " "); got != want {
		t.Fatalf("tools = %q, want %q", got, want)
	}
}

func TestTimerDecodesEachAction(t *testing.T) {
	for name, tc := range map[string]struct {
		args map[string]any
		want TimerRequest
	}{
		"set in":            {map[string]any{"action": "set", "in": "10m", "label": " tea "}, TimerRequest{Action: TimerSet, In: "10m", Label: "tea"}},
		"set at":            {map[string]any{"action": "set", "at": "3pm"}, TimerRequest{Action: TimerSet, At: "3pm"}},
		"set with prompt":   {map[string]any{"action": "set", "in": "1m", "prompt": " draw a cat "}, TimerRequest{Action: TimerSet, In: "1m", Prompt: "draw a cat"}},
		"set, empty other":  {map[string]any{"action": "set", "in": "", "at": "tomorrow 9am", "id": ""}, TimerRequest{Action: TimerSet, At: "tomorrow 9am"}},
		"set, null other":   {map[string]any{"action": "set", "in": "5m", "at": nil}, TimerRequest{Action: TimerSet, In: "5m"}},
		"list":              {map[string]any{"action": "list"}, TimerRequest{Action: TimerList}},
		"list ignores rest": {map[string]any{"action": "list", "label": "x"}, TimerRequest{Action: TimerList}},
		"cancel":            {map[string]any{"action": "cancel", "id": "2"}, TimerRequest{Action: TimerCancel, ID: "2"}},
		"cancel, no id":     {map[string]any{"action": "cancel"}, TimerRequest{Action: TimerCancel}},
		"edit in":           {map[string]any{"action": "edit", "id": " tea ", "in": "20m"}, TimerRequest{Action: TimerEdit, ID: "tea", In: "20m"}},
		"edit all":          {map[string]any{"action": "edit", "id": "2", "at": "5pm", "label": "laundry", "prompt": "fold it"}, TimerRequest{Action: TimerEdit, ID: "2", At: "5pm", Label: "laundry", Prompt: "fold it"}},
		"edit, nothing":     {map[string]any{"action": "edit", "id": "2"}, TimerRequest{Action: TimerEdit, ID: "2"}},
		"repeat for":        {map[string]any{"action": "set", "every": "15m", "for": "5 hours", "prompt": "draw a boat"}, TimerRequest{Action: TimerSet, Every: "15m", For: "5 hours", Prompt: "draw a boat"}},
		"repeat count":      {map[string]any{"action": "set", "every": "1h", "at": "9am", "count": float64(3)}, TimerRequest{Action: TimerSet, At: "9am", Every: "1h", Count: 3}},
		"repeat count text": {map[string]any{"action": "set", "every": "1h", "count": "4"}, TimerRequest{Action: TimerSet, Every: "1h", Count: 4}},
		"repeat until":      {map[string]any{"action": "set", "every": "30m", "until": "6pm"}, TimerRequest{Action: TimerSet, Every: "30m", Until: "6pm"}},
		"set several": {map[string]any{"action": "set", "prompt": "stretch", "timers": []any{map[string]any{"in": "10m"}, map[string]any{"at": "3pm", "label": "call"}}},
			TimerRequest{Action: TimerSet, Batch: []TimerRequest{{Action: TimerSet, In: "10m", Prompt: "stretch"}, {Action: TimerSet, At: "3pm", Label: "call", Prompt: "stretch"}}}},
		"set a list of one":    {map[string]any{"action": "set", "timers": []any{map[string]any{"in": "10m"}}}, TimerRequest{Action: TimerSet, In: "10m"}},
		"cancel several":       {map[string]any{"action": "cancel", "ids": []any{"1", " tea ", "1"}}, TimerRequest{Action: TimerCancel, IDs: []string{"1", "tea"}}},
		"cancel a list of one": {map[string]any{"action": "cancel", "ids": []any{"3"}}, TimerRequest{Action: TimerCancel, ID: "3"}},
		"stopwatch start":      {map[string]any{"action": "start_stopwatch", "label": " run ", "in": "5m"}, TimerRequest{Action: StopwatchStart, Label: "run"}},
		"stopwatch stop":       {map[string]any{"action": "stop_stopwatch", "id": "4"}, TimerRequest{Action: StopwatchStop, ID: "4"}},
		"stopwatch, no id":     {map[string]any{"action": "stop_stopwatch"}, TimerRequest{Action: StopwatchStop}},
	} {
		got := decodeTimer([]api.ToolCall{timerCall(tc.args)}, true, true, "")
		if got.Request == nil || !reflect.DeepEqual(*got.Request, tc.want) {
			t.Errorf("%s: decoded %+v, want %+v", name, got, tc.want)
		}
	}
}

func TestTimerRefusesWhatItCannotDecode(t *testing.T) {
	set := timerCall(map[string]any{"action": "set", "in": "10m"})
	for name, tc := range map[string]struct {
		calls    []api.ToolCall
		offered  bool
		complete bool
		want     TimerRefusal
	}{
		"not offered":      {[]api.ToolCall{set}, false, true, TimerNotOffered},
		"incomplete":       {[]api.ToolCall{set}, true, false, TimerIncomplete},
		"beside a tool":    {[]api.ToolCall{set, named("write_file", map[string]any{"path": "x", "content": "y"})}, true, true, TimerNotAlone},
		"beside a control": {[]api.ToolCall{control("cancel", "job-1"), set}, true, true, TimerNotAlone},
		"no action":        {[]api.ToolCall{timerCall(map[string]any{"in": "10m"})}, true, true, TimerMalformed},
		"unknown action":   {[]api.ToolCall{timerCall(map[string]any{"action": "snooze"})}, true, true, TimerMalformed},
		"set with no time": {[]api.ToolCall{timerCall(map[string]any{"action": "set", "label": "tea"})}, true, true, TimerMalformed},
		"set with both":    {[]api.ToolCall{timerCall(map[string]any{"action": "set", "in": "10m", "at": "3pm"})}, true, true, TimerMalformed},
		"repeat, two ends": {[]api.ToolCall{timerCall(map[string]any{"action": "set", "every": "15m", "for": "1h", "count": 3})}, true, true, TimerMalformed},
		"end, no repeat":   {[]api.ToolCall{timerCall(map[string]any{"action": "set", "in": "15m", "count": 3})}, true, true, TimerMalformed},
		"count not whole":  {[]api.ToolCall{timerCall(map[string]any{"action": "set", "every": "15m", "count": 2.5})}, true, true, TimerMalformed},
		"bad list item":    {[]api.ToolCall{timerCall(map[string]any{"action": "set", "timers": []any{map[string]any{"in": "10m"}, map[string]any{"label": "x"}}})}, true, true, TimerMalformed},
		"edit a repeat":    {[]api.ToolCall{timerCall(map[string]any{"action": "edit", "id": "1", "every": "10m"})}, true, true, TimerMalformed},
		"edit with both":   {[]api.ToolCall{timerCall(map[string]any{"action": "edit", "id": "1", "in": "10m", "at": "3pm"})}, true, true, TimerMalformed},
		"unknown field":    {[]api.ToolCall{timerCall(map[string]any{"action": "set", "in": "10m", "repeat": "daily"})}, true, true, TimerMalformed},
		"wrong type":       {[]api.ToolCall{timerCall(map[string]any{"action": "set", "in": 10})}, true, true, TimerMalformed},
	} {
		got := decodeTimer(tc.calls, tc.offered, tc.complete, "On it.")
		if got.Request != nil || got.Refusal != tc.want || got.Spoken != "On it." {
			t.Errorf("%s: decoded %+v, want refusal %q", name, got, tc.want)
		}
	}
	if got := decodeTimer([]api.ToolCall{set, set}, true, true, ""); got.Request == nil || len(got.Request.Batch) != 0 {
		t.Errorf("an identical repeated call was not read as one: %+v", got)
	}
	other := timerCall(map[string]any{"action": "set", "at": "3pm", "label": "call"})
	got := decodeTimer([]api.ToolCall{set, other}, true, true, "")
	if want := []TimerRequest{{Action: TimerSet, In: "10m"}, {Action: TimerSet, At: "3pm", Label: "call"}}; got.Request == nil || !reflect.DeepEqual(got.Request.Batch, want) {
		t.Errorf("two set calls in one batch decoded %+v, want one set of both", got)
	}
	mixed := decodeTimer([]api.ToolCall{set, timerCall(map[string]any{"action": "edit", "id": "1", "label": "tea"}), timerCall(map[string]any{"action": "list"})}, true, true, "")
	if want := []TimerRequest{{Action: TimerSet, In: "10m"}, {Action: TimerEdit, ID: "1", Label: "tea"}, {Action: TimerList}}; mixed.Request == nil || mixed.Request.Action != TimerSteps || !reflect.DeepEqual(mixed.Request.Steps, want) {
		t.Errorf("a set, an edit and a list in one batch decoded %+v, want each in order", mixed)
	}
	cancels := []api.ToolCall{timerCall(map[string]any{"action": "cancel", "id": "1"}), timerCall(map[string]any{"action": "cancel", "id": "2"})}
	if got := decodeTimer(cancels, true, true, ""); got.Request == nil || !slices.Equal(got.Request.IDs, []string{"1", "2"}) {
		t.Errorf("two cancel calls in one batch decoded %+v", got)
	}
}

func TestTimerCallEndsTheTurn(t *testing.T) {
	o, sent := timerModel(t, calls(timerCall(map[string]any{"action": "set", "in": "10m", "label": "tea"})))
	turn := runRoutedTurn(t, o, "Set a tea timer for ten minutes.", liveTimers)
	got := endedAtTimer(t, o, turn, sent(), 1)
	if got.Request == nil || got.Request.In != "10m" || got.Request.Label != "tea" {
		t.Fatalf("timer = %+v", got)
	}
}

// Nothing beside a timer call runs.
func TestTimerBatchRunsNoSibling(t *testing.T) {
	for name, sibling := range map[string]api.ToolCall{
		"write":           named("write_file", map[string]any{"path": "result", "content": "written"}),
		"background work": named(backgroundWorkTool, nil),
	} {
		t.Run(name, func(t *testing.T) {
			o, sent := timerModel(t, calls(sibling, timerCall(map[string]any{"action": "list"})))
			o.cfg.VoiceJobControl = true
			opts := liveTimers
			opts.JobControl = true
			turn := runRoutedTurn(t, o, "What timers do I have?", opts)
			if got := endedAtTimer(t, o, turn, sent(), 1); got.Refusal != TimerNotAlone {
				t.Fatalf("timer = %+v, want refused as not alone", got)
			}
			if _, err := os.Stat(filepath.Join(o.workDir, "result")); !os.IsNotExist(err) {
				t.Fatal("a sibling wrote its file")
			}
		})
	}
}

// With the option on, a call where the tool was not offered runs nothing
// and is refused.
func TestTimerNotOfferedRunsNothing(t *testing.T) {
	routeOnly := liveTimers
	routeOnly.RouterToolsPolicy = RouterToolsRouteOnly
	o, sent := timerModel(t, calls(timerCall(map[string]any{"action": "list"})))
	turn := runRoutedTurn(t, o, "What timers do I have?", routeOnly)
	if got := endedAtTimer(t, o, turn, sent(), 1); got.Refusal != TimerNotOffered {
		t.Fatalf("timer = %+v, want not offered", got)
	}
}

// A repair attempt never offers the tool; a call on what it returns is
// refused, judged by the attempt that produced it.
func TestTimerIsNeverOfferedOnARetry(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	o, sent := toolModel(t, true, func(w http.ResponseWriter, n int, req api.ChatRequest) {
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "XML syntax error on line 1: unexpected EOF"})
			return
		}
		_ = json.NewEncoder(w).Encode(toolResponse([]api.ToolCall{timerCall(map[string]any{"action": "list"})}))
	})
	o.cfg.VoiceTimers = true
	turn := runRoutedTurn(t, o, "What timers do I have?", liveTimers)
	requests := sent()
	if got := endedAtTimer(t, o, turn, requests, 2); got.Refusal != TimerNotOffered {
		t.Fatalf("timer = %+v, want not offered", got)
	}
	if !hasTool(requests[0].Tools, timerToolName) || hasTool(requests[1].Tools, timerToolName) {
		t.Fatal("the retry offered the timer tool")
	}
}

// A worker never has the tool: a call to it is an unknown tool, answered as
// one.
func TestWorkerCallToTimerIsAnUnknownTool(t *testing.T) {
	o, sent := timerModel(t, calls(timerCall(map[string]any{"action": "list"})), says("Done."))
	o.cfg.IsWorker = true
	answer, err := o.ThinkFull(t.Context(), "Write the result.", liveTimers)
	if err != nil || answer != "Done." {
		t.Fatalf("answer %q err %v", answer, err)
	}
	if result := toolResult(t, sent()[1], timerToolName); !strings.Contains(result, "unknown tool: timer") {
		t.Fatalf("timer result %q", result)
	}
}

// A turn that offers the tool carries the local date and time beside the
// newest input, never in the system prompt; one that does not, carries none.
func TestTimerTurnsCarryTheLocalTime(t *testing.T) {
	loc := time.FixedZone("TST", -5*3600)
	defer func(prev func() time.Time) { requestClock = prev }(requestClock)
	requestClock = func() time.Time { return time.Date(2026, 11, 28, 20, 4, 0, 0, time.UTC) }
	want := "[Local date and time now: Saturday, 28 November 2026, 3:04 PM TST.]"
	for name, tc := range map[string]struct {
		on   bool
		opts StreamOptions
		want bool
	}{
		"timers":     {true, liveTimers, true},
		"no timers":  {true, StreamOptions{ToolsEnabled: true, RouterToolsPolicy: RouterToolsDirect}, false},
		"option off": {false, liveTimers, false},
	} {
		t.Run(name, func(t *testing.T) {
			o, sent := timerModel(t, says("Sure."))
			o.cfg.VoiceTimers = tc.on
			o.cfg.RuntimeEnvLocation = loc
			runRoutedTurn(t, o, "Remind me at three.", tc.opts)
			msgs := sent()[0].Messages
			last := msgs[len(msgs)-1]
			if got := strings.Contains(last.Content, want); got != tc.want {
				t.Fatalf("newest input carries the time = %t, want %t: %q", got, tc.want, last.Content)
			}
			if strings.Contains(msgs[0].Content, "Local date and time") {
				t.Fatal("the system prompt carries the time")
			}
		})
	}
}
