package ollama

import (
	"regexp"
	"slices"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/textclean"
)

// replyPrefixGate holds only while the new response could be a replay. Once
// it diverges, it streams unchanged. Matching is exact apart from whitespace
// and a greeting in front; this deliberately does not guess whether paraphrases
// or quotations are bad.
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

// greetings are the words that open "Hey Lance," ahead of a reply.
var greetings = []string{"hey", "hi", "hello"}

var greeting = regexp.MustCompile(`(?i)^(?:hey|hi|hello)(?: [\p{L}\p{M}'’-]+){0,2} ?[.,!?—–]+ ?`)

// ReplyCore is a reply with its whitespace normalized and without a greeting in
// front. A model stuck on a sentence puts "Hey Lance," before it and otherwise
// says the same.
func ReplyCore(s string) string {
	s = NormalizeReplyPrefix(s)
	return s[len(greeting.FindString(s)):]
}

// maybeGreeting reports whether text, the start of a reply, could still become
// a greeting ReplyCore removes.
func maybeGreeting(text string) bool {
	words := strings.Fields(strings.ToLower(text))
	if len(words) == 0 || len(words) > 3 || strings.ContainsAny(text, ".,!?—–:;") {
		return false
	}
	return slices.ContainsFunc(greetings, func(g string) bool {
		return words[0] == g || (len(words) == 1 && strings.HasPrefix(g, words[0]))
	})
}

func (g *replyPrefixGate) feed(s string) string {
	if g.prior == "" && len(g.also) == 0 {
		return s
	}
	g.pending.WriteString(s)
	if g.repeat {
		return ""
	}
	text := ReplyCore(g.pending.String())
	possible := maybeGreeting(text)
	for _, earlier := range append([]string{g.prior}, g.also...) {
		earlier = ReplyCore(earlier)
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
