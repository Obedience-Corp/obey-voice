package pipeline

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

func TestRecordMeetingPhrases(t *testing.T) {
	ctx := RouteContext{RecordsMeetings: true, NarrationActive: true}
	for _, said := range []string{
		"Record this meeting.", "record the meeting", "Record our meeting please", "Hey, can you record this meeting?",
		"Okay, record this meeting now.", "Please record this meeting", "Could you please record this meeting for me?",
		"Start recording this meeting", "Begin recording the meeting.", "Start a meeting recording", "Start the meeting recording now",
		"Start meeting recording", "Start a recording of this meeting", "Go ahead and record this meeting", "Alright, so record the meeting",
		"Record this call.", "Record a meeting.", "Start recording.", "Okay, start recording now", "Start recording the interview",
	} {
		if kind, ok := classifyPhrase(said, ctx); !ok || kind != RouteMeetingRecord {
			t.Errorf("%q = %q, %t", said, kind, ok)
		}
		if kind, _ := classifyPhrase(said, RouteContext{}); kind == RouteMeetingRecord {
			t.Errorf("%q starts a recording where none can be made", said)
		}
	}
	for _, said := range []string{
		"Did you record this meeting?", "Don't record this meeting", "How do I record a meeting?", "Can you record meetings?",
		"I want to record this meeting later", "Record this meeting in my calendar", "Record the meeting notes in a file",
		"Stop recording this meeting", "Should we record this meeting", "Can you record a meeting?", "Set a timer and record this meeting",
		"Write down that I have to record the meeting",
		"Record this conversation", "Record a video", "Start recording my screen", "When did you start recording?",
	} {
		if kind, ok := classifyPhrase(said, ctx); ok {
			t.Errorf("%q = %q, want the model to decide", said, kind)
		}
	}
}

type meetingHarness struct {
	*timerHarness
	mu    sync.Mutex
	asked []events.MeetingRequested
}

func newMeetingHarness(t *testing.T) *meetingHarness {
	h := &meetingHarness{timerHarness: newTimerHarness(t)}
	h.p.MeetingRecording, h.p.CanRecordMeeting = true, func() bool { return true }
	events.Subscribe(h.p.Events, func(e events.MeetingRequested) {
		h.mu.Lock()
		h.asked = append(h.asked, e)
		h.mu.Unlock()
	})
	return h
}

func (h *meetingHarness) requests() []events.MeetingRequested {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.asked)
}

func TestSayingRecordThisMeetingStartsItWithoutTheModel(t *testing.T) {
	for _, voice := range []bool{true, false} {
		h := newMeetingHarness(t)
		r := h.turn(voice, "Record this meeting.", nil)
		if r.err != nil || r.chats != 0 {
			t.Fatalf("voice %t: err %v, model requests %d", voice, r.err, r.chats)
		}
		if got := h.requests(); len(got) != 1 || got[0].Title != "" {
			t.Fatalf("voice %t: requests = %+v", voice, got)
		}
		if len(r.spoken) != 0 {
			t.Fatalf("voice %t: spoke %q over the recording", voice, r.spoken)
		}
		if len(r.added) != 2 || r.added[0].Content != "Record this meeting." || r.added[1].Content != "Recording the meeting." {
			t.Fatalf("voice %t: history = %+v", voice, r.added)
		}
	}
}

func TestAskingInOtherWordsStartsItThroughTheTool(t *testing.T) {
	for _, voice := range []bool{true, false} {
		h := newMeetingHarness(t)
		r := h.turn(voice, "We're about to do planning, take notes on it.", replies(batch(toolCall("record_meeting", "title", "planning"))))
		if r.err != nil || r.chats != 1 || !slices.Contains(r.tools[0], "record_meeting") {
			t.Fatalf("voice %t: err %v, requests %d, tools %q", voice, r.err, r.chats, r.tools)
		}
		if got := h.requests(); len(got) != 1 || got[0].Title != "planning" {
			t.Fatalf("voice %t: requests = %+v", voice, got)
		}
		if n := len(r.added); n == 0 || r.added[n-1].Role != "assistant" || r.added[n-1].Content != "Recording the meeting." {
			t.Fatalf("voice %t: history = %+v", voice, r.added)
		}
	}
}

// What the persona was asked beside the recording is answered first.
func TestARecordingAskedForWithMoreFollowsTheReply(t *testing.T) {
	for _, voice := range []bool{true, false} {
		h := newMeetingHarness(t)
		r := h.turn(voice, "Set a tea timer for ten minutes and record the standup.", replies(
			batch(timerToolCall("action", "set", "in", "10m", "label", "tea"), toolCall("record_meeting", "title", "standup")), said("The timer is set.")))
		if r.err != nil || len(h.p.Timers.List()) != 1 {
			t.Fatalf("voice %t: err %v, timers %+v", voice, r.err, h.p.Timers.List())
		}
		if !slices.Contains(r.spoken, "The timer is set.") {
			t.Fatalf("voice %t: spoken = %q", voice, r.spoken)
		}
		if got := h.requests(); len(got) != 1 || got[0].Title != "standup" {
			t.Fatalf("voice %t: requests = %+v", voice, got)
		}
	}
}

func TestNoRecordingWhereNoneCanBeMade(t *testing.T) {
	for name, off := range map[string]func(*Pipeline){
		"setting off":   func(p *Pipeline) { p.MeetingRecording = false },
		"no recorder":   func(p *Pipeline) { p.CanRecordMeeting = nil },
		"device cannot": func(p *Pipeline) { p.CanRecordMeeting = func() bool { return false } },
	} {
		h := newMeetingHarness(t)
		off(h.p)
		r := h.turn(true, "Record this meeting.", replies(said("I can't record from here.")))
		if r.chats != 1 || slices.Contains(r.tools[0], "record_meeting") || len(h.requests()) != 0 {
			t.Fatalf("%s: requests %d, tools %q, recordings %+v", name, r.chats, r.tools, h.requests())
		}
	}
}

// After the recording the conversation holds one line about it, and the model
// alone is told where the transcript is.
func TestTheNextTurnKnowsAboutTheRecordedMeeting(t *testing.T) {
	h := newMeetingHarness(t)
	h.turn(true, "Record this meeting.", nil)
	line := h.p.MeetingRecorded(RecordedMeeting{Title: "planning", Length: 32 * time.Minute, Transcript: "/meetings/planning/meeting.md"})
	if line != "Recorded “planning”, 32 minutes." {
		t.Fatalf("line = %q", line)
	}
	r := h.turn(true, "Summarize that.", replies(said("It was about planning.")))
	if r.err != nil {
		t.Fatal(r.err)
	}
	h.personaControlHarness.mu.Lock()
	messages := h.lastRequest.Messages
	h.personaControlHarness.mu.Unlock()
	told := false
	for _, m := range messages {
		told = told || strings.Contains(m.Content, line) && strings.Contains(m.Content, "/meetings/planning/meeting.md")
	}
	if !told {
		t.Fatalf("the model was not told where the transcript is: %+v", messages)
	}
	found := 0
	for _, turn := range h.live.History() {
		if turn.Content == line {
			found++
			if !turn.HostLine || !strings.Contains(turn.HostNote, "/meetings/planning/meeting.md") {
				t.Fatalf("turn = %+v", turn)
			}
		}
	}
	if found != 1 {
		t.Fatalf("the line is in the history %d times", found)
	}
}

// A device's recording is written down after it has been told of.
func TestADevicesTranscriptIsToldOfOnceItIsThere(t *testing.T) {
	h := newMeetingHarness(t)
	notes := func() (all []string) {
		h.turn(false, "Thanks.", nil)
		for _, turn := range h.live.History() {
			if turn.HostNote != "" {
				all = append(all, turn.Content+" "+turn.HostNote)
			}
		}
		return all
	}
	h.p.MeetingRecorded(RecordedMeeting{Length: time.Minute})
	if got := notes(); len(got) != 1 || !strings.Contains(got[0], "still being made") {
		t.Fatalf("notes = %q", got)
	}
	h.p.MeetingTranscribed(RecordedMeeting{Length: time.Minute, Transcript: "/meetings/x.meeting/meeting.md"})
	if got := notes(); len(got) != 2 || !strings.HasPrefix(got[1], "The transcript of the meeting is ready.") || !strings.Contains(got[1], "/meetings/x.meeting/meeting.md") {
		t.Fatalf("notes = %q", got)
	}
}

type lengthPlayer struct {
	audio.Engine
	played int
}

func (p *lengthPlayer) PlayStream(ctx context.Context, stream *audio.PCMStream) (*audio.Playback, error) {
	for range stream.Frames() {
	}
	p.played++
	return p.Engine.PlayStream(ctx, stream)
}

func TestRecordingChimeSoundsWhileTheConversationIsSilent(t *testing.T) {
	h := newMeetingHarness(t)
	spy := &lengthPlayer{Engine: h.p.Player}
	h.p.Player = spy
	h.p.SetOutputAway(true)
	h.p.PlayRecordingChime(t.Context(), true)
	h.p.PlayRecordingChime(t.Context(), false)
	if spy.played != 2 {
		t.Fatalf("chimes = %d, want 2", spy.played)
	}
	h.p.SetOutputMuted(true)
	h.p.PlayRecordingChime(t.Context(), true)
	if spy.played != 2 {
		t.Fatal("chimed in a conversation the person muted")
	}
}
