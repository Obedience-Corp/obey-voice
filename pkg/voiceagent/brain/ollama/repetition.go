package ollama

import (
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/textclean"
)

// replyPrefixGate holds only while the new response could be a replay. Once
// it diverges, it streams unchanged. Matching is exact apart from whitespace;
// this deliberately does not guess whether paraphrases or quotations are bad.
type replyPrefixGate struct {
	prior string
	// also holds earlier answers already given more than once: a model stuck
	// on a sentence returns to it after one fresh reply.
	also    []string
	pending strings.Builder
	repeat  bool
	// matched is the earlier answer the response replayed.
	matched string
}

func NormalizeReplyPrefix(s string) string { return strings.Join(strings.Fields(s), " ") }

func (g *replyPrefixGate) feed(s string) string {
	if g.prior == "" && len(g.also) == 0 {
		return s
	}
	g.pending.WriteString(s)
	if g.repeat {
		return ""
	}
	text := NormalizeReplyPrefix(g.pending.String())
	possible := false
	for _, earlier := range append([]string{g.prior}, g.also...) {
		if earlier == "" {
			continue
		}
		if strings.HasPrefix(text, earlier) {
			g.repeat, g.matched = true, earlier
			return ""
		}
		possible = possible || strings.HasPrefix(earlier, text)
	}
	if possible {
		return ""
	}
	return g.release()
}

func (g *replyPrefixGate) release() string {
	text := g.pending.String()
	g.pending.Reset()
	g.prior, g.also = "", nil
	return text
}

// restatementSkip reports whether soFar is still a restatement of already —
// text this turn already streamed, usually before a tool call. Local models
// often emit the spoken line, fire a phantom tool, then emit the same line
// again. Forwarding the second copy is how Veronica said one sentence twice.
// soFar is compared as speakable text: think tags in a restated Content
// must not hide that it is the same reply.
func restatementSkip(already, soFar string) bool {
	already = strings.TrimSpace(already)
	soFar = strings.TrimSpace(textclean.StripThinkBlocks(soFar))
	if already == "" || soFar == "" {
		return false
	}
	return soFar == already || strings.HasPrefix(already, soFar)
}
