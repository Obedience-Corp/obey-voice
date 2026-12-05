package brain

import (
	"context"
	"testing"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// A tool that is offered but missing from the table would be shown as
// "other" and refused to a strict worker without anyone deciding so.
func TestEveryOfferedToolIsRegistered(t *testing.T) {
	for _, c := range offeredToolCases(t) {
		for _, tool := range c.tools {
			if _, ok := builtinTools[tool.Function.Name]; !ok {
				t.Errorf("%s: %s is offered but not in builtinTools", c.name, tool.Function.Name)
			}
		}
	}
}

func TestUnknownToolIsAnError(t *testing.T) {
	var ended ToolResult
	s := &toolSession{onEnd: func(r ToolResult) { ended = r }}
	call := api.ToolCall{Function: api.ToolCallFunction{Name: "no_such_tool"}}
	got := s.execute(context.Background(), t.TempDir(), call)
	if got != "error: unknown tool: no_such_tool" {
		t.Fatalf("result = %q", got)
	}
	if ended.Outcome == nil || ended.Outcome.Status != events.ToolOutcomeFailed || ended.Err != "error: unknown tool: no_such_tool" {
		t.Fatalf("ended = %+v, outcome = %+v", ended, ended.Outcome)
	}
}
