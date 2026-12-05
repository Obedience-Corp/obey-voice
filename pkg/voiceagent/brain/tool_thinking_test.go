package brain

import (
	"fmt"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"testing"

	"github.com/ollama/ollama/api"
)

// A tool-call message goes back with the reasoning the model wrote before it,
// as the model wrote it, so the next request extends what the server already
// holds instead of rewriting the last reply.
func TestToolCallReasoningIsSentBackWithinTheTurn(t *testing.T) {
	for _, streaming := range []bool{true, false} {
		run := runRounds(t, t.Context(), streaming, true, StreamOptions{ToolsEnabled: true}, func(n int, req api.ChatRequest) api.ChatResponse {
			if n <= 2 {
				resp := toolResponse(readFileCall(fmt.Sprintf("f%d.txt", n)))
				resp.Message.Thinking = fmt.Sprintf("I should read file %d.", n)
				return resp
			}
			return answerResponse("done")
		})
		if run.err != nil || len(run.reqs) != 3 {
			t.Fatalf("streaming=%v: err=%v requests=%d", streaming, run.err, len(run.reqs))
		}
		var got []string
		for _, m := range run.reqs[2].Messages {
			if m.Role == "assistant" && len(m.ToolCalls) > 0 {
				got = append(got, m.Thinking)
			}
		}
		if len(got) != 2 || got[0] != "I should read file 1." || got[1] != "I should read file 2." {
			t.Fatalf("streaming=%v: reasoning sent back = %q", streaming, got)
		}
	}
}

// The reasoning stays with its tool call at the next input: a model whose
// template keeps it would otherwise read the whole tool exchange again.
func TestToolCallReasoningIsKeptAtTheNextTurn(t *testing.T) {
	o := &OllamaBrain{}
	o.appendMessage(api.Message{Role: "user", Content: "Read it."}, nil)
	o.appendMessage(api.Message{Role: "assistant", Thinking: "I should read it.", ToolCalls: readFileCall("f.txt")}, nil)
	if o.history[1].Thinking != "I should read it." {
		t.Fatalf("reasoning not kept in the turn: %+v", o.history[1])
	}
	o.appendMessage(api.Message{Role: "user", Content: "Thanks."}, nil)
	if o.history[1].Thinking != "I should read it." {
		t.Fatalf("reasoning dropped at the next turn: %+v", o.history[1])
	}
	if turns := o.CanonicalHistory(); len(turns) != 3 {
		t.Fatalf("canonical = %+v", turns)
	}
}

// A group chat rebuilds a persona's context from the shared turns when
// another persona has spoken; the reasoning of its own tool calls stays.
func TestToolCallReasoningSurvivesARebuiltContext(t *testing.T) {
	o := &OllamaBrain{cfg: &config.Config{ActivePersona: "ember", AgentName: "Ember", MaxHistory: 40}}
	o.appendMessage(api.Message{Role: "user", Content: "Read it."}, nil)
	o.appendMessage(api.Message{Role: "assistant", Thinking: "I should read it.", ToolCalls: readFileCall("f.txt")}, nil)
	turns := append(o.CanonicalHistory(), Turn{Role: "assistant", PersonaID: "scout", PersonaDisplayName: "Scout", Content: "Hello."})
	if err := o.ImportHistory(turns); err != nil {
		t.Fatal(err)
	}
	if got := o.history[1]; len(got.ToolCalls) != 1 || got.Thinking != "I should read it." {
		t.Fatalf("rebuilt tool call = %+v", got)
	}
}
