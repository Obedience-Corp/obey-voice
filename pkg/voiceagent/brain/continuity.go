package brain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/continuity"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/ollama/ollama/api"
)

// ErrPromptBudget is the hard refuse when a Chat request would exceed 90% of
// num_ctx. Compact treats this as "trim and continue", not a user-facing
// RecoveryReply.
var ErrPromptBudget = errors.New("context exceeds safe prompt budget")

// AddContinuityNote is the projection boundary shared with worker briefs. Call
// only while owning the provider conversation (as with History/LoadHistory).
func (o *OllamaBrain) AddContinuityNote(raw string, p continuity.Provenance) string {
	note, entry := continuity.ProjectToolResult(raw, p)
	// A route decision is bookkeeping; it would only crowd real notes out.
	if o.cfg != nil && o.cfg.ContinuityArchiveEnabled && p.ToolName != "route" {
		o.archive.Add(entry)
	}
	o.emitContinuity(events.Info{Message: fmt.Sprintf("continuity.projection tool=%s raw_bytes=%d projected_bytes=%d", entry.Provenance.ToolName, len(raw), len(note))})
	return note
}

// AddDelegationNote projects a worker brief with its job ID as provenance.
func (o *OllamaBrain) AddDelegationNote(brief, sourceRef string) string {
	return o.AddContinuityNote(brief, continuity.Provenance{ToolName: "agent_delegate", SourceRef: sourceRef})
}

// projectedToolResult is what the model reads: the whole result, bounded by
// the tool's own cap and trimmed only by fitContext under pressure. The note
// goes to the archive. read_skill is the exception: its body is already
// spliced into this turn's context.
func (o *OllamaBrain) projectedToolResult(tc api.ToolCall, raw string) api.Message {
	if o.cfg != nil && o.cfg.ContinuityProjectionEnabled {
		note := o.AddContinuityNote(raw, continuity.Provenance{ToolName: tc.Function.Name})
		if tc.Function.Name == "read_skill" && !customAgent(o.cfg) {
			raw = note
		}
	}
	// Preserve native tool role and call IDs: recent Ollama/Qwen requires paired
	// tool messages. A projection is untrusted tool data, not assistant authority.
	return toolResultMessage(tc, raw)
}

// archiveTurns is the one way evicted history enters the archive. Whole user
// turns are packed into as few notes as fit, and only a single turn larger
// than a note is clipped. turns, when aligned with messages, identifies route
// bookkeeping after a persona switch has quoted it as shared context.
func (o *OllamaBrain) archiveTurns(messages []api.Message, turns []Turn) {
	if o.cfg == nil || !o.cfg.ContinuityArchiveEnabled || len(messages) == 0 {
		return
	}
	if len(turns) != len(messages) {
		turns = nil
	}
	// The turns dropped here leave the context, so a recall block chosen
	// before they were archived no longer covers what the context lacks.
	o.recall.set = false
	var note strings.Builder
	flush := func() {
		if note.Len() > 0 {
			o.archive.Add(continuity.Entry{Kind: "turn_block", Summary: note.String()})
			note.Reset()
		}
	}
	for start := 0; start < len(messages); {
		end := start + 1
		for end < len(messages) && messages[end].Role != "user" {
			end++
		}
		var turn strings.Builder
		for i := start; i < end; i++ {
			var t *Turn
			if turns != nil {
				t = &turns[i]
			}
			turn.WriteString(o.archiveLine(messages[i], t))
		}
		if note.Len() > 0 && note.Len()+turn.Len() > continuity.NoteBytes {
			flush()
		}
		note.WriteString(turn.String())
		start = end
	}
	flush()
}

// archiveLine is one message as an archive line. A chat turn archives as the
// user line and the spoken reply; a route call adds a line only for text the
// model wrote alongside it, and a route result adds nothing.
func (o *OllamaBrain) archiveLine(m api.Message, t *Turn) string {
	if routeBookkeeping(m, t) {
		return ""
	}
	role, content := m.Role, m.Content
	if t != nil && t.Role == "user" {
		content = withoutImageNotes(content, t.Attachments)
	}
	if role == "user" {
		content = o.userLine(content)
	}
	if role == ollamaSharedRole {
		role = "shared conversation"
	}
	if role == ollamaSharedToolRole {
		role = "shared tool result"
	}
	return role + ": " + continuity.Clip(content, 512) + "\n"
}

func routeBookkeeping(m api.Message, t *Turn) bool {
	if t != nil {
		if t.Role == "tool" {
			return t.ToolName == "route"
		}
		return strings.TrimSpace(t.Content) == "" && len(t.ToolCalls) > 0 && onlyRouteCalls(t.ToolCalls)
	}
	if m.Role == "tool" {
		return m.ToolName == "route"
	}
	if m.Role != "assistant" || strings.TrimSpace(m.Content) != "" || len(m.ToolCalls) == 0 {
		return false
	}
	for _, call := range m.ToolCalls {
		if call.Function.Name != "route" {
			return false
		}
	}
	return true
}

func onlyRouteCalls(calls []TurnToolCall) bool {
	for _, call := range calls {
		if call.Name != "route" {
			return false
		}
	}
	return true
}

// ContinuityArchive exposes bounded session-local provenance for explicit
// follow-up integrations. It never becomes persisted session history.
func (o *OllamaBrain) ContinuityArchive() []continuity.Entry { return o.archive.Snapshot() }

// ContinuityNotes supplies recent summaries to compaction, never raw payloads.
func (o *OllamaBrain) ContinuityNotes() string {
	entries := o.archive.Snapshot()
	var b strings.Builder
	for i := len(entries) - 1; i >= 0; i-- {
		if b.Len()+len(entries[i].Summary) > continuity.NoteBytes {
			break
		}
		b.WriteString(entries[i].Summary + "\n")
	}
	return b.String()
}

func (o *OllamaBrain) effectiveNumCtx() int {
	return o.numCtxFor(o.contextHighWater)
}

// numCtxFor is effectiveNumCtx over a snapshot of the high-water mark, for a
// caller on another goroutine.
func (o *OllamaBrain) numCtxFor(highWater int) int {
	if o.audioResolver != nil {
		if o.cfg == nil || o.cfg.OllamaNumCtx <= 0 {
			return nativeContextCeiling
		}
		return min(o.cfg.OllamaNumCtx, nativeContextCeiling)
	}
	if o.cfg == nil {
		return 0
	}
	return max(o.cfg.OllamaNumCtx, highWater)
}

// setContextHighWater publishes the mark to a Warmup that may be reading it.
func (o *OllamaBrain) setContextHighWater(n int) {
	o.stateMu.Lock()
	o.contextHighWater = n
	o.stateMu.Unlock()
}

func (o *OllamaBrain) expandContext() bool {
	if o.cfg == nil || o.cfg.OllamaNumCtx <= 0 {
		return false
	}
	from := o.effectiveNumCtx()
	to := continuity.NextContext(from, o.cfg.ContinuityNumCtxCeil)
	if to == from {
		return false
	}
	o.setContextHighWater(to)
	o.emitContinuity(events.Info{Message: fmt.Sprintf("continuity.num_ctx_expand from=%d to=%d", from, to)})
	return true
}

// NeedsContinuityCompact includes the incoming user text. Skill/tool additions
// are rechecked by the provider before every HTTP request.
func (o *OllamaBrain) NeedsContinuityCompact(input string) bool {
	if o.cfg == nil || o.cfg.ContinuitySoftLimitRatio <= 0 || o.effectiveNumCtx() <= 0 || len(o.history) < 2 {
		return false
	}
	ratio := min(o.cfg.ContinuitySoftLimitRatio, 0.9)
	return float64(o.estimateTokens("")+(len(input)+19)/4) > float64(o.effectiveNumCtx())*ratio
}

// BoundedByTokens reports whether the token budget, not a message count,
// decides when conversation leaves the window. It needs the budget trigger,
// which summarizes a window that fills, and the archive, which keeps what a
// trim removes.
func (o *OllamaBrain) BoundedByTokens() bool {
	return o.cfg != nil && o.cfg.ContinuityArchiveEnabled && o.cfg.ContinuitySoftLimitRatio > 0 && o.effectiveNumCtx() > 0
}

func (o *OllamaBrain) ContinuityCompactFiller() bool {
	return o.cfg != nil && o.cfg.ContinuityCompactFiller
}

func (o *OllamaBrain) contextBudgetError(skillCtx string, tools api.Tools) error {
	return o.messagesBudgetError(o.buildMessages(skillCtx), tools)
}

func (o *OllamaBrain) messagesBudgetError(messages []api.Message, tools api.Tools) error {
	if o.audioProjectionBlocked.Load() {
		return ErrAudioProjection
	}
	if o.audioResolver != nil {
		return o.nativeMessagesBudgetError(messages, tools)
	}
	if o.effectiveNumCtx() <= 0 {
		return nil
	}
	est := estimateMessageTokens(messages, tools)
	if est > o.effectiveNumCtx()*9/10 {
		return fmt.Errorf("%w (%d estimated tokens, num_ctx=%d); shorten the input or compact the conversation", ErrPromptBudget, est, o.effectiveNumCtx())
	}
	return nil
}

func estimateMessageTokens(messages []api.Message, tools api.Tools) int {
	bytes := 0
	for _, m := range messages {
		bytes += len(m.Content) + len(m.Thinking) + 16
		if len(m.ToolCalls) > 0 {
			encoded, _ := json.Marshal(m.ToolCalls)
			bytes += len(encoded)
		}
	}
	if len(tools) > 0 {
		encoded, _ := json.Marshal(tools)
		bytes += len(encoded)
	}
	return (bytes + 3) / 4
}

// compactionMessages promotes bounded archive summaries as paired tool data.
// Archived tool content must never gain a user/system instruction role. Omit
// recall when it would crowd out the existing conversation and compact prompt.
func (o *OllamaBrain) compactionMessages(skillCtx string) []api.Message {
	return o.withRecalledNotes(o.buildMessages(skillCtx), o.ContinuityNotes())
}

// withRecalledNotes places notes, as a recall_context result, before the
// newest user message.
func (o *OllamaBrain) withRecalledNotes(messages []api.Message, notes string) []api.Message {
	// Explicit-reference recall may already have promoted archive data.
	for _, m := range messages {
		if m.Role == "tool" && m.ToolCallID == "continuity-recall" {
			return messages
		}
	}
	if notes == "" || len(messages) < 2 {
		return messages
	}
	recalled := []api.Message{
		{Role: "assistant", ToolCalls: []api.ToolCall{{ID: "continuity-recall", Function: api.ToolCallFunction{Name: "recall_context", Arguments: api.NewToolCallFunctionArguments()}}}},
		{Role: "tool", ToolName: "recall_context", ToolCallID: "continuity-recall", Content: notes},
	}
	// Insert immediately before the newest user message, the summarize
	// instruction or a worker's task or correction, where no tool call is
	// waiting for its result. A worker's last message is often a tool result.
	end := len(messages) - 1
	for end > 0 && messages[end].Role != "user" {
		end--
	}
	if end < 1 {
		// No user message: before the last one, as always, unless that
		// would come between a call and its result.
		end = len(messages) - 1
		if messages[end].Role == "tool" {
			return messages
		}
	}
	result := append([]api.Message(nil), messages[:end]...)
	result = append(result, recalled...)
	result = append(result, messages[end:]...)
	if o.messagesBudgetError(result, nil) != nil {
		return messages
	}
	return result
}

// compactForContinuation uses a separate, tools-disabled request. It commits
// history only after a complete, nonempty summary; failure leaves it untouched.
func (o *OllamaBrain) compactForContinuation(ctx context.Context) error {
	if len(o.history) < 2 {
		return nil
	}
	before := append([]api.Message(nil), o.history...)
	messages := o.compactionMessages("")
	messages = append(messages, api.Message{Role: "user", Content: "Summarize the conversation for continuation. Preserve the user's latest request, names, identifiers, decisions, and tool findings. Use at most 300 words. Do not execute tools."})
	if err := o.messagesBudgetError(messages, nil); err != nil {
		return err
	}
	req := o.newChatRequest(messages, nil)
	stream := false
	req.Stream = &stream
	var summary, reason string
	err := o.chat(withModelRequestPurpose(ctx, PurposeCompaction), req, func(r api.ChatResponse) error { summary += r.Message.Content; reason = r.DoneReason; return nil })
	if err != nil {
		return err
	}
	summary = cleanForVoice(summary)
	if strings.TrimSpace(summary) == "" || reason == "length" {
		return errors.New("continuation summary incomplete")
	}
	// Retain the current user/tool group so no result is orphaned.
	start := lastUserIndex(before)
	if start < 0 {
		start = len(before)
	}
	o.archiveTurns(before[:start], o.working[:min(start, len(o.working))])
	o.history = append([]api.Message{{Role: ollamaSharedRole, Content: "Shared conversation notes: " + continuity.Clip(summary, 4096)}}, before[start:]...)
	workingStart := start
	if workingStart > len(o.working) {
		workingStart = len(o.working)
	}
	working := append([]Turn{{Role: "assistant", Content: "Shared conversation notes: " + continuity.Clip(summary, 4096)}}, o.working[workingStart:]...)
	o.working = working
	return nil
}

// recallNotes is an explicit, deterministic lookup: references such as workitem
// IDs, or an explicit request for earlier context, can promote archived notes.
// Ordinary turns keep their byte-stable prompt prefix and incur no recall.
//
// The block is chosen once per user turn. It sits before the request it
// answers, and every tool result archives a note, so choosing it again on
// each round of a tool loop would change it, and Ollama would read the request
// and every tool exchange after it again. A note archived during the turn
// describes a result the turn still holds.
func (o *OllamaBrain) recallNotes() string {
	if o.recall.set && o.recall.inputs == o.inputs {
		return o.recall.notes
	}
	notes := o.chooseRecallNotes()
	o.recall.inputs, o.recall.set, o.recall.notes = o.inputs, true, notes
	return notes
}

func (o *OllamaBrain) chooseRecallNotes() string {
	index := lastUserIndex(o.history)
	if index < 0 {
		return ""
	}
	_, input := decodeOllamaUser(o.history[index].Content)
	if index < len(o.working) {
		input = withoutImageNotes(input, o.working[index].Attachments)
	}
	input = strings.ToLower(input)
	earlier := strings.Contains(input, "earlier") || strings.Contains(input, "previous") || strings.Contains(input, "what did we")
	var refs []string
	for _, word := range strings.Fields(input) {
		word = strings.Trim(word, ".,?!;:\"'()[]")
		if strings.HasPrefix(word, "wi-") || strings.HasPrefix(word, "job-") {
			refs = append(refs, word)
		}
	}
	if !earlier && len(refs) == 0 {
		return ""
	}
	entries := o.archive.Snapshot()
	var b strings.Builder
	for i := len(entries) - 1; i >= 0; i-- {
		matches := earlier
		for _, ref := range refs {
			matches = matches || strings.Contains(strings.ToLower(entries[i].Summary), ref)
		}
		if !matches {
			continue
		}
		remaining := continuity.NoteBytes - b.Len()
		if remaining <= 3 {
			break
		}
		b.WriteString(continuity.Clip(entries[i].Summary+"\n", remaining))
	}
	return b.String()
}

func recallMessages(notes string) []api.Message {
	return []api.Message{
		{Role: "assistant", ToolCalls: []api.ToolCall{{ID: "continuity-recall", Function: api.ToolCallFunction{Name: "recall_context", Arguments: api.NewToolCallFunctionArguments()}}}},
		{Role: "tool", ToolName: "recall_context", ToolCallID: "continuity-recall", Content: notes},
	}
}

// ReseedContinuity replaces hot history after same-session compaction. Unlike
// LoadHistory (session restore), this intentionally keeps the session archive.
func (o *OllamaBrain) ReseedContinuity(turns []Turn) {
	o.archiveTurns(o.history, o.working)
	// The synthetic summary is shared context, not a reply authored by the
	// currently active persona. Keep the durable canonical transcript intact.
	o.loadHistoryProjectionForPersona(turns, false, true)
	o.maybeEmitContinuityBudget("")
}
