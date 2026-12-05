package brain

import (
	"errors"
	"strings"
)

// ErrThinkingLoop stops a request whose reasoning keeps repeating itself. A
// continuation would only restart the loop, so the turn ends instead.
var ErrThinkingLoop = errors.New("the model kept repeating its reasoning; generation stopped")

const (
	// loopSentenceMin ignores short stock phrases ("Let me think.").
	loopSentenceMin = 30
	// loopRepeats is how often one sentence may appear before it is a loop.
	loopRepeats = 4
)

// thinkingLoop watches one request's reasoning for a sentence that keeps
// coming back, as a model stuck between the same two thoughts does.
type thinkingLoop struct {
	pending strings.Builder
	seen    map[string]int
}

// add takes the next reasoning chunk and reports whether a sentence has now
// appeared loopRepeats times.
func (l *thinkingLoop) add(chunk string) bool {
	if chunk == "" {
		return false
	}
	l.pending.WriteString(chunk)
	text := l.pending.String()
	end := strings.LastIndexAny(text, ".?!\n")
	if end < 0 {
		return false
	}
	l.pending.Reset()
	l.pending.WriteString(text[end+1:])
	if l.seen == nil {
		l.seen = map[string]int{}
	}
	looped := false
	for _, sentence := range strings.FieldsFunc(text[:end+1], func(r rune) bool { return strings.ContainsRune(".?!\n", r) }) {
		key := strings.Join(strings.Fields(strings.ToLower(sentence)), " ")
		if len(key) < loopSentenceMin {
			continue
		}
		l.seen[key]++
		looped = looped || l.seen[key] >= loopRepeats
	}
	return looped
}
