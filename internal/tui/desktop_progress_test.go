package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

func TestDesktopStateSaysWhatGoesOn(t *testing.T) {
	m := desktopModel{app: App{cfg: &config.Config{}, conversation: newConversation("Obey")}, rt: fakeRuntime()}
	if s := m.state(); s.Context != nil || s.Todo != nil || s.Stopwatches != nil {
		t.Fatalf("a new conversation tells of what is not there: %+v %+v %+v", s.Context, s.Todo, s.Stopwatches)
	}
	c := &m.app.conversation
	c.handleEvent(events.ContinuityBudget{EstTokens: 1300, SoftLimit: 2500, NumCtx: 3200})
	c.handleEvent(events.CompactionProgress{Stage: "summarize"})
	c.handleEvent(events.TodoChanged{Persona: "obey", Name: "Obey", Items: []events.TodoItem{{Text: "Copy it", Status: "in_progress"}}})
	begun := time.Now().Add(-time.Minute)
	c.handleEvent(events.TimersChanged{Stopwatches: []events.StopwatchView{{ID: "w1", Label: "tea", StartedAt: begun}}})
	c.handleEvent(events.UserInput{Text: "Is it\n there? " + strings.Repeat("x", 300)})

	s := m.state()
	if want := (DesktopContext{Tokens: 1300, Window: 3200, ShortenAt: 2500, Shortening: "summarize"}); s.Context == nil || *s.Context != want {
		t.Errorf("context = %+v, want %+v", s.Context, want)
	}
	if s.Todo == nil || s.Todo.Name != "Obey" || len(s.Todo.Items) != 1 {
		t.Errorf("todo = %+v", s.Todo)
	}
	if len(s.Stopwatches) != 1 || s.Stopwatches[0].ID != "w1" || !s.Stopwatches[0].StartedAt.Equal(begun) {
		t.Errorf("stopwatches = %+v", s.Stopwatches)
	}
	last := s.Activity[len(s.Activity)-1]
	if !strings.HasPrefix(last.Asked, "Is it there? xxx") || len([]rune(last.Asked)) > askedShown || time.Since(last.At) > time.Minute {
		t.Errorf("the question's entry = %+v", last)
	}

	c.handleEvent(events.ConversationCleared{})
	if s := m.state(); s.Context != nil || s.Todo != nil {
		t.Errorf("cleared, it still tells %+v and %+v", s.Context, s.Todo)
	}
}

func TestDesktopAnswerSaysWhereItsTimeWent(t *testing.T) {
	const ms = time.Millisecond
	m := desktopModel{app: App{cfg: &config.Config{}, conversation: newConversation("Obey")}, rt: fakeRuntime()}
	c := &m.app.conversation
	c.handleEvent(events.UserInput{Text: "Look"})
	c.handleEvent(events.ToolCallFinished{Name: "list_files", Elapsed: 400 * ms})
	c.handleEvent(events.ResponseSpeakableStarted{})
	c.handleEvent(events.ToolCallFinished{Name: "later", Elapsed: 5000 * ms})
	c.handleEvent(events.ResponseReady{Response: "Here it is."})
	c.handleEvent(events.TurnMetrics{Outcome: "completed", FirstTokenElapsed: 1000 * ms, FirstSpeakableElapsed: 3000 * ms,
		TTFAElapsed: 4500 * ms, PlaybackCompleteElapsed: 9500 * ms, TTSProvider: "kokoro"})
	want := DesktopTimes{Reading: 1000, Thinking: 1600, Tools: 400, Voice: 1500, First: 4500, Spoke: 5000, Provider: "kokoro"}
	turns := m.state().Turns
	if got := turns[len(turns)-1].Times; got == nil || *got != want {
		t.Fatalf("times = %+v, want %+v", got, want)
	}

	// Listening on for nobody is no answer, and must not change the last one.
	c.handleEvent(events.TurnMetrics{Outcome: "timed_out", FirstTokenElapsed: ms})
	// A typed answer that is not spoken has no voice.
	c.handleEvent(events.UserInput{Text: "And?"})
	c.handleEvent(events.ResponseReady{Response: "That is all."})
	c.handleEvent(events.TurnMetrics{Outcome: "completed", FirstTokenElapsed: 200 * ms, FirstSpeakableElapsed: 300 * ms, TTSProvider: "kokoro"})
	turns = m.state().Turns
	if got := *turns[1].Times; got != want {
		t.Errorf("the first answer's times became %+v", got)
	}
	if got, want := *turns[3].Times, (DesktopTimes{Reading: 200, Thinking: 100, First: 300}); got != want {
		t.Errorf("times = %+v, want %+v", got, want)
	}
}

func TestDesktopAnswerCountsTurningSpeechIntoText(t *testing.T) {
	clock := answerClock{transcribing: time.Now().Add(-500 * time.Millisecond)}
	clock.asked()
	got := clock.times(events.TurnMetrics{FirstTokenElapsed: time.Second, FirstSpeakableElapsed: time.Second})
	if got.Heard < 500 || got.Heard > 1500 || got.First != got.Heard+1000 {
		t.Errorf("times = %+v", got)
	}
}
