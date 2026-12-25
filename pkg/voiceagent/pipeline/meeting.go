package pipeline

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/prompts"
)

// recordsMeetings reports whether a request in this conversation can start a
// meeting recording now.
func (p *Pipeline) recordsMeetings() bool {
	return p.MeetingRecording && p.CanRecordMeeting != nil && p.CanRecordMeeting()
}

// startRequestedMeeting has the display record the meeting a finished turn
// asked for. A turn the person cut short starts nothing, and says so.
func (p *Pipeline) startRequestedMeeting(metrics *turnMetrics, interrupted bool) {
	if metrics.recordMeeting == nil {
		return
	}
	if interrupted {
		p.emit(events.Info{Message: "The meeting is not being recorded, because the reply was stopped. Ask again to record it."})
		return
	}
	p.meetingAsked.Store(&metrics.response)
	p.emit(events.MeetingRequested{Title: metrics.recordMeeting.Title})
}

// meetingStartLine is the reply shown and kept for the turn that asked for a
// recording: what the persona said, or a line of the host's that is not
// spoken, since the chime says it.
func meetingStartLine(req *brain.RecordMeeting) string {
	if req != nil {
		if spoken := strings.TrimSpace(brain.CleanForVoice(req.Spoken)); spoken != "" {
			return spoken
		}
	}
	return "Recording the meeting."
}

// RecordedMeeting is a finished recording that was asked for in this
// conversation.
type RecordedMeeting struct {
	Title  string
	Length time.Duration
	// Transcript is the file its words are in, here where the tools run.
	// Empty while it is still being made.
	Transcript string
}

// MeetingRecorded has the conversation remember a recording it started: the
// line returned, which the display shows, and with it where the transcript
// is, for the model alone. The host commits it at its next idle point or
// admission, so it may be called at any time.
func (p *Pipeline) MeetingRecorded(m RecordedMeeting) string {
	length := spokenDuration(m.Length)
	line := "Recorded the meeting, " + length + "."
	if m.Title != "" {
		line = "Recorded “" + m.Title + "”, " + length + "."
	}
	return p.noteMeeting(line, m)
}

// MeetingNotRecorded has the conversation remember that a recording it asked
// for came to nothing.
func (p *Pipeline) MeetingNotRecorded() string {
	return p.noteMeeting("The meeting was not recorded.", RecordedMeeting{})
}

// MeetingTranscribed has the conversation remember that the transcript of a
// recording it started is there now, as MeetingRecorded does the recording.
func (p *Pipeline) MeetingTranscribed(m RecordedMeeting) string {
	line := "The transcript of the meeting is ready."
	if m.Title != "" {
		line = "The transcript of “" + m.Title + "” is ready."
	}
	return p.noteMeeting(line, m)
}

func (p *Pipeline) noteMeeting(line string, m RecordedMeeting) string {
	a := p.Agency
	if a == nil {
		return line
	}
	name, values := "meeting-recorded", map[string]string{"length": spokenDuration(m.Length), "path": m.Transcript}
	switch {
	case m.Length <= 0:
		name, values = "meeting-not-recorded", nil
	case m.Transcript == "":
		name, values = "meeting-transcribing", nil
	}
	note, err := prompts.RenderSystem(config.PromptsDirFrom(a.currentConfig()), name, values)
	if err != nil {
		p.emit(events.Error{Stage: "prompt", Message: err.Error()})
	}
	reply := workerReply{Text: line, note: note}
	reply.Scope = p.ConversationScope()
	if asked := p.meetingAsked.Load(); asked != nil {
		reply.Envelope = *asked
	}
	a.mu.Lock()
	a.workerReplies = append(a.workerReplies, reply)
	a.mu.Unlock()
	return line
}

// appendHostLine records a line of the host's own with its note for the
// model.
func (p *Pipeline) appendHostLine(provider brain.Provider, text, note string, identity *brain.TurnIdentity) error {
	turn := assistantTurn(text, identity, time.Now().UTC())
	turn.HostLine, turn.HostNote = true, note
	if continuity, ok := provider.(brain.ContinuityTransferProvider); ok {
		return appendContinuityHistory(continuity, []brain.Turn{turn})
	}
	if t := p.transcriptFor(provider); t != nil {
		return p.appendTranscript(t, turn)
	}
	if projection, ok := provider.(brain.HistoryProjectionProvider); ok {
		return projection.ImportHistory(append(provider.History(), turn))
	}
	return appendResponse(provider, text+" "+note, identity)
}

var (
	recordingStarts = sync.OnceValue(func() []float32 { return renderChime(587.3, 880) })
	recordingEnds   = sync.OnceValue(func() []float32 { return renderChime(880, 587.3) })
)

// PlayRecordingChime plays the sound a meeting recording starts or ends
// with, unless the person muted this conversation. The conversation's own
// speech is off while a meeting is recorded; this is not part of it.
func (p *Pipeline) PlayRecordingChime(ctx context.Context, starts bool) {
	if p.outputMuted.Load() {
		return
	}
	if starts {
		p.playChime(ctx, recordingStarts())
		return
	}
	p.playChime(ctx, recordingEnds())
}
