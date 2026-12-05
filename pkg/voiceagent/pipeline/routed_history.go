package pipeline

import (
	"fmt"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
)

// routedToolCall is a host-handled tool call and the result recorded for it.
type routedToolCall struct {
	calls   []brain.TurnToolCall
	results []string
}

// appendRoutedHistory commits host-authored replies through the same canonical
// projection used by persona acknowledgements. It never imports event history
// or changes the conversation/work lifetime.
func (p *Pipeline) appendRoutedHistory(metrics *turnMetrics, request, reply string) error {
	projection, hasProjection := p.Brain.(brain.HistoryProjectionProvider)
	continuity, hasContinuity := p.Brain.(brain.ContinuityTransferProvider)
	transcript := p.transcriptFor(p.Brain)
	if !hasProjection && !hasContinuity && transcript == nil {
		if metrics.responseIdentity() != nil {
			return fmt.Errorf("routed reply requires canonical history projection")
		}
		return nil // Legacy providers retain their existing history ownership.
	}
	var turns []brain.Turn
	if transcript != nil {
		turns = transcript.Turns()
	} else {
		turns = p.Brain.History()
	}
	var additions []brain.Turn
	now := time.Now().UTC()
	// A route chosen after a model turn already owns its input. A deterministic
	// route has no new user turn, even when the preceding input was identical.
	alreadyAppended := false
	for i := metrics.historyAtAdmission; i < len(turns); i++ {
		if turns[i].Role == "user" {
			alreadyAppended = true
			break
		}
	}
	if !alreadyAppended {
		input := brain.Turn{Role: "user", Content: metrics.originalInput, Speaker: metrics.speaker, At: now, Utterance: metrics.input.Clone(), AudioRetained: metrics.audioRetained}
		if request != input.Content {
			input.RoutedInput = request
		}
		additions = append(additions, input)
	}
	if reply != "" {
		identity := metrics.responseIdentity()
		stamp := func(t brain.Turn) brain.Turn {
			if identity != nil {
				t.PersonaID, t.PersonaDisplayName, t.PromptHash, t.ResponseID = identity.PersonaID, identity.PersonaDisplayName, identity.PromptHash, identity.ResponseID
			}
			return t
		}
		if routed := metrics.routedTool; routed != nil && len(routed.calls) > 0 {
			additions = append(additions, stamp(brain.Turn{Role: "assistant", ToolCalls: routed.calls, At: now}))
			for i, call := range routed.calls {
				additions = append(additions, stamp(brain.Turn{Role: "tool", ToolName: call.Name, ToolCallID: call.ID, Content: routed.results[i], At: now}))
			}
		}
		line := brain.Turn{Role: "assistant", Content: reply, HostNote: metrics.routedNote, HostLine: true, At: now}
		if taken := metrics.routeTaken; taken != nil && taken.State == "accepted" {
			line.JobID = taken.JobID
		}
		additions = append(additions, stamp(line))
	}
	var err error
	switch {
	case hasContinuity:
		err = appendContinuityHistory(continuity, additions)
		// A spawn or routed reply ends the turn without a model reply to
		// trim after, so it is bounded here.
		if bounded, ok := p.Brain.(interface{ BoundHostTurns(int) }); ok && err == nil {
			bounded.BoundHostTurns(len(additions))
		}
	case hasProjection:
		err = projection.ImportHistory(append(turns, additions...))
	default:
		err = p.appendTranscript(transcript, additions...)
	}
	if err != nil {
		return fmt.Errorf("record routed reply: %w", err)
	}
	return nil
}
