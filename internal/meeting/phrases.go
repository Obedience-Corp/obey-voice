package meeting

import (
	"strings"
	"unicode"
)

// DefaultStopPhrases end a recording when spoken as a full utterance, see
// SaidToStop.
var DefaultStopPhrases = []string{"stop recording", "end meeting", "stop listening"}

// aroundStopPhrase are words people say with a stop phrase that change nothing
// about what they want.
var aroundStopPhrase = map[string]bool{
	"alright": true, "all": true, "right": true, "okay": true, "ok": true, "so": true, "and": true,
	"now": true, "well": true, "um": true, "uh": true, "hey": true, "please": true, "thanks": true,
	"thank": true, "you": true,
}

// SaidToStop is whether text is one of phrases, which StopPhraseSet made, with
// no more around it than words like "alright" and "please". An utterance that
// merely mentions stopping is not.
func SaidToStop(phrases map[string]bool, text string) bool {
	if phrases[NormalizeStopPhrase(text)] {
		return true
	}
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(".,!?", r) })
	for len(words) > 0 && aroundStopPhrase[words[0]] {
		words = words[1:]
	}
	for len(words) > 0 && aroundStopPhrase[words[len(words)-1]] {
		words = words[:len(words)-1]
	}
	return phrases[strings.Join(words, " ")]
}

// NormalizeStopPhrase lowercases, trims, and strips trailing punctuation
// that STT output often carries (mirrors internal/app command normalization).
func NormalizeStopPhrase(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.TrimSpace(strings.TrimRight(s, ".,!?"))
}

// StopPhraseSet builds the normalized match set from DefaultStopPhrases + extras.
func StopPhraseSet(extra []string) map[string]bool {
	set := make(map[string]bool, len(DefaultStopPhrases)+len(extra))
	for _, p := range DefaultStopPhrases {
		set[NormalizeStopPhrase(p)] = true
	}
	for _, p := range extra {
		if n := NormalizeStopPhrase(p); n != "" {
			set[n] = true
		}
	}
	return set
}
