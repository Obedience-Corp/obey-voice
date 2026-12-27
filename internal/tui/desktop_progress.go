package tui

import (
	"cmp"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/charmbracelet/x/ansi"
)

// askedShown is how much of a question the activity log repeats.
const askedShown = 200

// DesktopContext is how full the model's memory of the conversation is, once
// the first request told. At ShortenAt its oldest part is summarized, and
// Shortening is the stage of that while it goes on.
type DesktopContext struct {
	Tokens     int    `json:"tokens"`
	Window     int    `json:"window"`
	ShortenAt  int    `json:"shorten_at"`
	Shortening string `json:"shortening,omitempty"`
}

// DesktopTimes is where the time of one answer went, in milliseconds, until
// First: its first sound, or its first word when it was not spoken. Heard is
// turning speech into text, and comes before the rest. Spoke is how long it
// spoke.
type DesktopTimes struct {
	Heard    int64  `json:"heard,omitzero"`
	Reading  int64  `json:"reading,omitzero"`
	Thinking int64  `json:"thinking,omitzero"`
	Tools    int64  `json:"tools,omitzero"`
	Voice    int64  `json:"voice,omitzero"`
	First    int64  `json:"first,omitzero"`
	Spoke    int64  `json:"spoke,omitzero"`
	Provider string `json:"voice_provider,omitempty"`
}

// DesktopTodo is a persona's working list.
type DesktopTodo struct {
	Persona string            `json:"persona"`
	Name    string            `json:"name"`
	Items   []events.TodoItem `json:"items"`
}

type DesktopStopwatch struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	Name      string    `json:"name"`
	StartedAt time.Time `json:"started_at"`
}

// askedLine is a question on one line, cut short.
func askedLine(text string) string {
	return ansi.Truncate(strings.Join(strings.Fields(text), " "), askedShown, "…")
}

// answerClock is what a turn's own metrics do not carry.
type answerClock struct {
	transcribing time.Time
	heard, tools time.Duration
	answering    bool
}

func (c *answerClock) asked() {
	if !c.transcribing.IsZero() {
		c.heard = time.Since(c.transcribing)
	}
	c.transcribing = time.Time{}
}

// used counts a tool's time while nothing of the answer is there yet.
func (c *answerClock) used(d time.Duration) {
	if !c.answering {
		c.tools += d
	}
}

func (c answerClock) times(e events.TurnMetrics) *DesktopTimes {
	word := cmp.Or(e.FirstSpeakableElapsed, e.FirstTokenElapsed)
	first := cmp.Or(e.TTFAElapsed, word)
	if first <= 0 {
		return nil
	}
	token := cmp.Or(e.FirstTokenElapsed, word)
	tools := min(c.tools, max(0, word-token))
	times := DesktopTimes{
		Heard:    c.heard.Milliseconds(),
		Reading:  token.Milliseconds(),
		Thinking: max(0, word-token-tools).Milliseconds(),
		Tools:    tools.Milliseconds(),
		First:    (c.heard + first).Milliseconds(),
	}
	if e.TTFAElapsed > 0 {
		times.Voice = max(0, e.TTFAElapsed-word).Milliseconds()
		times.Spoke = max(0, e.PlaybackCompleteElapsed-e.TTFAElapsed).Milliseconds()
		times.Provider = e.TTSProvider
	}
	return &times
}

// keepTimes gives the answer that has just ended the times it took.
func (m *conversationModel) keepTimes(e events.TurnMetrics) {
	clock := m.answerClock
	m.answerClock = answerClock{}
	if e.Outcome == "timed_out" || len(m.plainTurns) == 0 {
		return
	}
	if last := &m.plainTurns[len(m.plainTurns)-1]; last.role == "assistant" && last.times == nil {
		last.times = clock.times(e)
	}
}

func (m conversationModel) desktopContext() *DesktopContext {
	if !m.contextKnown {
		return nil
	}
	b := m.contextBudget
	return &DesktopContext{
		Tokens: b.EstTokens, Window: b.NumCtx,
		ShortenAt: cmp.Or(max(0, b.SoftLimit), b.NumCtx*8/10), Shortening: m.compactStage,
	}
}

func (m conversationModel) desktopTodo() *DesktopTodo {
	if len(m.todo.Items) == 0 {
		return nil
	}
	return &DesktopTodo{Persona: m.todo.Persona, Name: todoOwner(m.todo), Items: m.todo.Items}
}

func (m conversationModel) desktopActivity() []DesktopActivity {
	log := m.activity[max(0, len(m.activity)-200):]
	out := make([]DesktopActivity, 0, len(log))
	for _, item := range log {
		out = append(out, DesktopActivity{
			Stage: item.stage, Detail: ansi.Strip(item.detail), Milliseconds: item.elapsed.Milliseconds(),
			At: m.startedAt.Add(item.at), Asked: item.asked,
		})
	}
	return out
}

func (s timerStrip) desktopStopwatches() []DesktopStopwatch {
	var out []DesktopStopwatch
	for _, w := range s.watches {
		out = append(out, DesktopStopwatch{ID: w.ID, Label: w.Label, Name: stopwatchEntryName(w), StartedAt: w.StartedAt})
	}
	return out
}
