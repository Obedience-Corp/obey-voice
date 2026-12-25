package brain

import (
	"strings"
	"testing"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
)

var liveMeetings = StreamOptions{ToolsEnabled: true, RouterToolsPolicy: RouterToolsDirect, RecordMeeting: true}

func recordCall(args map[string]any) api.ToolCall {
	return api.ToolCall{ID: "record-1", Function: api.ToolCallFunction{Name: recordMeetingToolName, Arguments: mustArgs(args)}}
}

func TestRecordMeetingIsOfferedOnlyOnLiveDirectTurnsAnsweringAPerson(t *testing.T) {
	o, _ := controlModel(t)
	worker, _ := controlModel(t)
	worker.cfg.IsWorker = true
	custom, _ := controlModel(t)
	custom.cfg.CustomAgent = true
	with := func(f func(*StreamOptions)) StreamOptions {
		opts := liveMeetings
		f(&opts)
		return opts
	}
	for name, tc := range map[string]struct {
		brain *OllamaBrain
		opts  StreamOptions
		want  bool
	}{
		"live direct":            {o, liveMeetings, true},
		"nowhere to record":      {o, with(func(s *StreamOptions) { s.RecordMeeting = false }), false},
		"worker":                 {worker, liveMeetings, false},
		"another product":        {custom, liveMeetings, false},
		"background":             {o, with(func(s *StreamOptions) { s.Background = true }), false},
		"continuation":           {o, with(func(s *StreamOptions) { s.AgentContinuation = true }), false},
		"discussion":             {o, with(func(s *StreamOptions) { s.Discussion = &discussion.Directive{} }), false},
		"retry":                  {o, with(func(s *StreamOptions) { s.RetryInput = true }), false},
		"tools off":              {o, with(func(s *StreamOptions) { s.ToolsEnabled = false }), false},
		"route only":             {o, with(func(s *StreamOptions) { s.RouterToolsPolicy = RouterToolsRouteOnly }), false},
		"beside the other tools": {o, with(func(s *StreamOptions) { s.JobControl, s.Timers = true, true }), true},
	} {
		if got := hasTool(tc.brain.turnToolSession(t.Context(), tc.opts).tools(), recordMeetingToolName); got != tc.want {
			t.Errorf("%s: record_meeting offered = %t", name, got)
		}
	}
}

func TestRecordMeetingEndsTheTurn(t *testing.T) {
	spokenFirst := toolResponse([]api.ToolCall{recordCall(map[string]any{"title": " weekly \n planning "})})
	spokenFirst.Message.Content = "Sure, starting now."
	for name, tc := range map[string]struct {
		round []api.ChatResponse
		want  RecordMeeting
	}{
		"no title":     {calls(recordCall(nil)), RecordMeeting{}},
		"title, words": {[]api.ChatResponse{spokenFirst}, RecordMeeting{Title: "weekly planning", Spoken: "Sure, starting now."}},
		"asked twice":  {calls(recordCall(map[string]any{"title": "standup"}), recordCall(nil)), RecordMeeting{Title: "standup"}},
	} {
		t.Run(name, func(t *testing.T) {
			o, sent := controlModel(t, tc.round)
			turn := runRoutedTurn(t, o, "Could you take notes on what we say in here?", liveMeetings)
			if turn.result.Err != nil || turn.result.Route != RecordMeetingRoute || turn.result.RecordMeeting == nil {
				t.Fatalf("result = %+v", turn.result)
			}
			if got := *turn.result.RecordMeeting; got != tc.want {
				t.Fatalf("request = %+v, want %+v", got, tc.want)
			}
			if len(sent()) != 1 {
				t.Fatalf("requests = %d, want 1", len(sent()))
			}
			noRouteExchangeInHistory(t, o)
		})
	}
}

// A recording asked for beside something else follows the whole reply, and
// does not depend on the model asking for it again.
func TestRecordMeetingBesideAnotherCallStartsAfterTheReply(t *testing.T) {
	o, sent := controlModel(t,
		calls(timerCall(map[string]any{"action": "set", "in": "10m", "label": "wrap up"}), recordCall(map[string]any{"title": "standup"})),
		says("The timer is set."))
	o.cfg.VoiceTimers = true
	keeper := &fakeKeeper{}
	opts := keeping(keeper)
	opts.RecordMeeting = true
	turn := runRoutedTurn(t, o, "Remind me to wrap up in ten minutes and record this meeting.", opts)
	if turn.result.Err != nil || turn.result.Route != "" || turn.answer != "The timer is set." || len(keeper.all()) != 1 {
		t.Fatalf("answer %q, timers %+v, result %+v", turn.answer, keeper.all(), turn.result)
	}
	if got := turn.result.RecordMeeting; got == nil || got.Title != "standup" {
		t.Fatalf("recording = %+v", got)
	}
	messages := sent()[1].Messages
	if last := messages[len(messages)-1]; last.Role != "tool" || !strings.Contains(last.Content, "as soon as this reply is over") {
		t.Fatalf("last message = %+v", last)
	}
}

func TestRecordMeetingBesideAHandOffIsKept(t *testing.T) {
	work := api.ToolCall{ID: "work-1", Function: api.ToolCallFunction{Name: backgroundWorkTool, Arguments: mustArgs(map[string]any{"task": "Look up the venue."})}}
	o, _ := controlModel(t, calls(work, recordCall(nil)))
	opts := liveMeetings
	opts.BackgroundWorker = true
	turn := runRoutedTurn(t, o, "Have a worker look up the venue, and record this meeting.", opts)
	if turn.result.Route != "spawn" || turn.result.RecordMeeting == nil {
		t.Fatalf("result = %+v", turn.result)
	}
}

func TestRecordMeetingNotOfferedDoesNotRecord(t *testing.T) {
	o, _ := controlModel(t, calls(recordCall(nil)), says("I can't record from here."))
	opts := liveMeetings
	opts.RecordMeeting = false
	turn := runRoutedTurn(t, o, "Take notes on this call.", opts)
	if turn.result.Route != "" || turn.result.RecordMeeting != nil || turn.answer != "I can't record from here." {
		t.Fatalf("answer %q, result %+v", turn.answer, turn.result)
	}
}
