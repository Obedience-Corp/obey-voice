package brain

import (
	"strings"

	"github.com/ollama/ollama/api"
)

const recordMeetingToolName = "record_meeting"

// RecordMeetingRoute is StreamResult.Route for a turn that ended at a
// record_meeting call. StreamResult.RecordMeeting carries the request.
const RecordMeetingRoute = "record_meeting"

const recordMeetingDescription = `Start a new recording of the meeting, call or interview the user is in, on the device they are talking to you from. Use it only when the user asks you to record or take notes of what people in the room say, such as "record this meeting" or "take notes on this call". It does not open or read a recording: for a question about a meeting that was recorded, use read_file on its transcript. Do not use it for a question about recording, for a meeting that is over or comes later, or because a meeting was only mentioned. Nothing is recorded unless you call it, so never say that you are recording without it. This conversation pauses while the recording runs and comes back when the user stops it, so if the user asked for anything else, do that too, in the same turn.`

// recordMeetingLater answers a record_meeting call made beside others: the
// turn goes on with what they returned, and the recording follows it.
const recordMeetingLater = "Done: the recording is set to start as soon as this reply is over. Tell the user so, with the rest of what they asked for, briefly. Do not call record_meeting again."

func recordMeetingTool() api.Tool {
	return api.Tool{Type: "function", Function: api.ToolFunction{
		Name:        recordMeetingToolName,
		Description: recordMeetingDescription,
		Parameters: api.ToolFunctionParameters{
			Type: "object",
			Properties: orderedProps(map[string]api.ToolProperty{
				"title": {Type: api.PropertyType{"string"}, Description: "What the meeting is about, in a few words, only if the user said it."},
			}),
		},
	}}
}

// RecordMeeting is a live turn's request to record a meeting.
type RecordMeeting struct {
	// Title is what the user called the meeting, empty when they did not.
	Title string
	// Spoken is what the persona said before the call.
	Spoken string
}

// offersRecordMeeting reports whether a turn's tools include record_meeting:
// the device the user is at can record now, and it is a live direct turn
// answering a person.
func (o *OllamaBrain) offersRecordMeeting(opts StreamOptions) bool {
	return opts.RecordMeeting && !customAgent(o.cfg) && opts.ToolsEnabled && o.answersLive(opts) &&
		opts.Control == nil && !opts.OmitTurnInstruction && !opts.RetryInput
}

// recordMeetingCall is the recording a batch of calls asks for, nil when it
// asks for none or was not offered one, and whether it asks for nothing else.
func recordMeetingCall(calls []api.ToolCall, offered api.Tools) (req *RecordMeeting, alone bool) {
	if !offersTool(offered, recordMeetingToolName) {
		return nil, false
	}
	alone = true
	for _, call := range calls {
		if strings.TrimSpace(call.Function.Name) != recordMeetingToolName {
			alone = false
			continue
		}
		if req == nil {
			req = &RecordMeeting{}
		}
		if title := strings.Join(strings.Fields(toolCallArg(call, "title")), " "); title != "" {
			req.Title = title
		}
	}
	return req, alone && req != nil
}
