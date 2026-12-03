package brain

import (
	"fmt"
	"testing"

	"github.com/ollama/ollama/api"
)

// oneToolTurn is a single request answered after rounds tool calls: two
// stored messages a round, plus the request and the reply.
func oneToolTurn(rounds int) []Turn {
	turns := []Turn{{Role: "user", Content: "get the service running"}}
	for r := range rounds {
		id := fmt.Sprintf("call-%02d", r)
		turns = append(turns,
			Turn{Role: "assistant", ToolCalls: []TurnToolCall{{ID: id, Name: "run_command", Arguments: "{}"}}},
			Turn{Role: "tool", ToolName: "run_command", ToolCallID: id, Content: "ok"})
	}
	return append(turns, Turn{Role: "assistant", Content: "It is running."})
}

func TestToolHeavyTurnStaysWhileTheWindowHasRoom(t *testing.T) {
	cfg := budgetConfig()
	o := &OllamaBrain{cfg: cfg}
	o.LoadHistory(oneToolTurn(55))
	o.trimHistory()
	if got := len(o.history); got <= cfg.MaxHistory*2 {
		t.Fatalf("fixture holds %d messages, want more than %d", got, cfg.MaxHistory*2)
	}
	notes := len(o.ContinuityArchive())
	for i := range 2 {
		o.history = append(o.history,
			api.Message{Role: "user", Content: fmt.Sprintf("follow-up %d", i)},
			api.Message{Role: "assistant", Content: "Sure."})
		o.trimHistory()
		if o.NeedsContinuityCompact("") {
			t.Fatalf("follow-up %d: fixture reached token pressure", i)
		}
		if o.history[0].Content != "get the service running" || len(o.ContinuityArchive()) != notes {
			t.Fatalf("follow-up %d: window opens on %q and the archive grew by %d notes; the tool turn left a window with room",
				i, o.history[0].Content, len(o.ContinuityArchive())-notes)
		}
	}
}

func TestMessageMarkStillBoundsAWindowWithNoTokenBudget(t *testing.T) {
	cfg := budgetConfig()
	cfg.ContinuitySoftLimitRatio = 0
	o := &OllamaBrain{cfg: cfg}
	o.LoadHistory(oneToolTurn(55))
	o.history = append(o.history,
		api.Message{Role: "user", Content: "follow-up"},
		api.Message{Role: "assistant", Content: "Sure."})
	o.trimHistory()
	if got := len(o.history); got > cfg.MaxHistory*2 {
		t.Fatalf("%d messages kept with the budget trigger off, want at most %d", got, cfg.MaxHistory*2)
	}
}
