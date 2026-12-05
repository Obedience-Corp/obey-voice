package brain

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ollama/ollama/api"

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

// fakeKeeper records the timer calls a turn carries out.
type fakeKeeper struct {
	mu   sync.Mutex
	reqs []TimerRequest
}

func (k *fakeKeeper) Settle(_ context.Context, req *TimerRequest) (string, string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.reqs = append(k.reqs, *req)
	return fmt.Sprintf("Timer %d is set: %s.", len(k.reqs), req.Label), "Set " + req.Label + "."
}

func (k *fakeKeeper) all() []TimerRequest {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.reqs)
}

func keeping(k TimerKeeper) StreamOptions {
	opts := liveTimers
	opts.TimerKeeper = k
	return opts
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
		"set in":               {map[string]any{"action": "set", "in": "10m", "label": " tea "}, TimerRequest{Action: TimerSet, In: "10m", Label: "tea"}},
		"set at":               {map[string]any{"action": "set", "at": "3pm"}, TimerRequest{Action: TimerSet, At: "3pm"}},
		"set with prompt":      {map[string]any{"action": "set", "in": "1m", "prompt": " draw a cat "}, TimerRequest{Action: TimerSet, In: "1m", Prompt: "draw a cat"}},
		"set, empty other":     {map[string]any{"action": "set", "in": "", "at": "tomorrow 9am", "id": ""}, TimerRequest{Action: TimerSet, At: "tomorrow 9am"}},
		"set, null other":      {map[string]any{"action": "set", "in": "5m", "at": nil}, TimerRequest{Action: TimerSet, In: "5m"}},
		"list":                 {map[string]any{"action": "list"}, TimerRequest{Action: TimerList}},
		"list ignores rest":    {map[string]any{"action": "list", "label": "x"}, TimerRequest{Action: TimerList}},
		"cancel":               {map[string]any{"action": "cancel", "id": "2"}, TimerRequest{Action: TimerCancel, ID: "2"}},
		"cancel, no id":        {map[string]any{"action": "cancel"}, TimerRequest{Action: TimerCancel}},
		"edit in":              {map[string]any{"action": "edit", "id": " tea ", "in": "20m"}, TimerRequest{Action: TimerEdit, ID: "tea", In: "20m"}},
		"edit all":             {map[string]any{"action": "edit", "id": "2", "at": "5pm", "label": "laundry", "prompt": "fold it"}, TimerRequest{Action: TimerEdit, ID: "2", At: "5pm", Label: "laundry", Prompt: "fold it"}},
		"edit, nothing":        {map[string]any{"action": "edit", "id": "2"}, TimerRequest{Action: TimerEdit, ID: "2"}},
		"repeat for":           {map[string]any{"action": "set", "every": "15m", "for": "5 hours", "prompt": "draw a boat"}, TimerRequest{Action: TimerSet, Every: "15m", For: "5 hours", Prompt: "draw a boat"}},
		"repeat count":         {map[string]any{"action": "set", "every": "1h", "at": "9am", "count": float64(3)}, TimerRequest{Action: TimerSet, At: "9am", Every: "1h", Count: 3}},
		"repeat count text":    {map[string]any{"action": "set", "every": "1h", "count": "4"}, TimerRequest{Action: TimerSet, Every: "1h", Count: 4}},
		"repeat until":         {map[string]any{"action": "set", "every": "30m", "until": "6pm"}, TimerRequest{Action: TimerSet, Every: "30m", Until: "6pm"}},
		"set several":          {map[string]any{"action": "set", "prompt": "stretch", "timers": []any{map[string]any{"in": "10m"}, map[string]any{"at": "3pm", "label": "call"}}}, TimerRequest{Action: TimerSet, Batch: []TimerRequest{{Action: TimerSet, In: "10m", Prompt: "stretch"}, {Action: TimerSet, At: "3pm", Label: "call", Prompt: "stretch"}}}},
		"set a list of one":    {map[string]any{"action": "set", "timers": []any{map[string]any{"in": "10m"}}}, TimerRequest{Action: TimerSet, In: "10m"}},
		"cancel several":       {map[string]any{"action": "cancel", "ids": []any{"1", " tea ", "1"}}, TimerRequest{Action: TimerCancel, IDs: []string{"1", "tea"}}},
		"cancel a list of one": {map[string]any{"action": "cancel", "ids": []any{"3"}}, TimerRequest{Action: TimerCancel, ID: "3"}},
		"stopwatch start":      {map[string]any{"action": "start_stopwatch", "label": " run ", "in": "5m"}, TimerRequest{Action: StopwatchStart, Label: "run"}},
		"stopwatch stop":       {map[string]any{"action": "stop_stopwatch", "id": "4"}, TimerRequest{Action: StopwatchStop, ID: "4"}},
		"stopwatch, no id":     {map[string]any{"action": "stop_stopwatch"}, TimerRequest{Action: StopwatchStop}},
	} {
		got, err := decodeTimerArgs(tc.args)
		if err != nil || !reflect.DeepEqual(*got, tc.want) {
			t.Errorf("%s: decoded %+v, %v; want %+v", name, got, err, tc.want)
		}
	}
}

// A call that cannot be read says why, so the model can put it right.
func TestTimerSaysWhatItCannotDecode(t *testing.T) {
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"no action":        {map[string]any{"in": "10m"}, `"action" is missing`},
		"unknown action":   {map[string]any{"action": "snooze"}, `unknown action "snooze"`},
		"set with no time": {map[string]any{"action": "set", "label": "tea"}, `set needs "in", "at" or "every"`},
		"set with both":    {map[string]any{"action": "set", "in": "10m", "at": "3pm"}, `set takes "in" or "at", not both`},
		"unknown field":    {map[string]any{"action": "set", "in": "10m", "repeat": "daily"}, `unknown field "repeat"`},
		"wrong type":       {map[string]any{"action": "set", "in": 10}, `"in" must be text`},
		"repeat, two ends": {map[string]any{"action": "set", "every": "15m", "for": "1h", "count": 3}, `at most one of "until", "for" and "count"`},
		"end, no repeat":   {map[string]any{"action": "set", "in": "15m", "count": 3}, `need "every"`},
		"count not whole":  {map[string]any{"action": "set", "every": "15m", "count": 2.5}, `"count" must be a whole number`},
		"bad list item":    {map[string]any{"action": "set", "timers": []any{map[string]any{"in": "10m"}, map[string]any{"label": "x"}}}, `timer 2 of the list`},
		"edit a repeat":    {map[string]any{"action": "edit", "id": "1", "every": "10m"}, "edit cannot change how a timer repeats"},
		"edit with both":   {map[string]any{"action": "edit", "id": "1", "in": "10m", "at": "3pm"}, `edit takes "in" or "at", not both`},
	} {
		if got, err := decodeTimerArgs(tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: decoded %+v, %v; want an error saying %q", name, got, err, tc.want)
		}
	}
}

// A timer call is a tool round: the model reads what it did and can make
// another, then answer.
func TestTimerCallsRunAsToolRounds(t *testing.T) {
	keeper := &fakeKeeper{}
	o, sent := timerModel(t,
		calls(timerCall(map[string]any{"action": "set", "in": "10m", "label": "tea"})),
		calls(timerCall(map[string]any{"action": "set", "at": "5pm", "label": "laundry"})),
		says("Both are set."))
	turn := runRoutedTurn(t, o, "Tea in ten, then laundry at five.", keeping(keeper))
	if turn.result.Err != nil || turn.result.Route != "" || turn.answer != "Both are set." {
		t.Fatalf("turn = %+v, answer %q", turn.result, turn.answer)
	}
	if got := keeper.all(); len(got) != 2 || got[0].Label != "tea" || got[1].Label != "laundry" {
		t.Fatalf("carried out %+v", got)
	}
	requests := sent()
	if len(requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(requests))
	}
	if result := toolResult(t, requests[1], timerToolName); result != "Timer 1 is set: tea." {
		t.Fatalf("first result %q", result)
	}
	if !hasTool(requests[1].Tools, timerToolName) || !hasTool(requests[2].Tools, timerToolName) {
		t.Fatal("the tool was not offered again after a timer round")
	}
}

// A malformed call is answered with what is wrong and nothing is done.
func TestMalformedTimerCallTellsTheModel(t *testing.T) {
	keeper := &fakeKeeper{}
	o, sent := timerModel(t, calls(timerCall(map[string]any{"action": "set", "in": "10m", "at": "3pm"})), says("Which did you mean?"))
	runRoutedTurn(t, o, "Set it.", keeping(keeper))
	if result := toolResult(t, sent()[1], timerToolName); !strings.Contains(result, `error: set takes "in" or "at", not both`) {
		t.Fatalf("result %q", result)
	}
	if n := len(keeper.all()); n != 0 {
		t.Fatalf("carried out %d calls", n)
	}
}

// A reply cut at its output limit carries out none of its timer calls: its
// last call may have lost its end.
func TestCutOffTimerCallIsNotCarriedOut(t *testing.T) {
	keeper := &fakeKeeper{}
	cut := []api.ChatResponse{{Message: api.Message{Role: "assistant", ToolCalls: []api.ToolCall{timerCall(map[string]any{"action": "set", "in": "5m", "prompt": "draw"})}}, Done: true, DoneReason: "length"}}
	o, _ := timerModel(t, cut, says("Sorry, try again."))
	if turn := runRoutedTurn(t, o, "Set lots.", keeping(keeper)); turn.result.Err == nil {
		t.Fatalf("a cut reply did not fail the turn: %+v", turn.result)
	}
	if n := len(keeper.all()); n != 0 {
		t.Fatalf("carried out %d calls", n)
	}
}

// A model that keeps setting timers one at a time is stopped and answers.
func TestTimerCallsPerTurnAreCapped(t *testing.T) {
	keeper := &fakeKeeper{}
	var rounds [][]api.ChatResponse
	for i := range maxTimerCallsPerTurn {
		rounds = append(rounds, calls(timerCall(map[string]any{"action": "set", "in": "10m", "label": fmt.Sprintf("t%d", i)})))
	}
	rounds = append(rounds, says("Set as many as I could."))
	o, sent := timerModel(t, rounds...)
	turn := runRoutedTurn(t, o, "Keep setting timers.", keeping(keeper))
	if n := len(keeper.all()); n != maxTimerCallsPerTurn {
		t.Fatalf("carried out %d calls, want %d", n, maxTimerCallsPerTurn)
	}
	requests := sent()
	if turn.result.Err != nil || turn.answer != "Set as many as I could." || len(requests) != maxTimerCallsPerTurn+1 || len(requests[maxTimerCallsPerTurn].Tools) != 0 {
		t.Fatalf("turn err %v, answer %q, %d requests", turn.result.Err, turn.answer, len(requests))
	}
}

// A worker never has the tool: a call to it is answered as unavailable.
func TestWorkerCallToTimerIsAnUnknownTool(t *testing.T) {
	o, sent := timerModel(t, calls(timerCall(map[string]any{"action": "list"})), says("Done."))
	o.cfg.IsWorker = true
	answer, err := o.ThinkFull(t.Context(), "Write the result.", liveTimers)
	if err != nil || answer != "Done." {
		t.Fatalf("answer %q err %v", answer, err)
	}
	if result := toolResult(t, sent()[1], timerToolName); !strings.Contains(result, "timer is not available") {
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
