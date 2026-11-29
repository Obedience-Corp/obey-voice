package summon

import (
	"regexp"
	"strings"
	"sync"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// productNamePattern also accepts the transcriber spellings "Obey-Voice",
// "Obey - Voice", "Obey—Voice", "Obey_Voice" and "ObeyVoice". A comma, period
// or line break never joins the words.
//
// The name is the running product's, which is fixed for the life of the
// process outside tests, so the compiled pattern is kept per name.
func productNamePattern() *regexp.Regexp {
	name := config.CurrentProduct().Name
	if cached, ok := productNamePatterns.Load(name); ok {
		return cached.(*regexp.Regexp)
	}
	words := strings.Fields(name)
	for i, word := range words {
		words[i] = regexp.QuoteMeta(word)
	}
	pattern := regexp.MustCompile(`(?i)\b` + strings.Join(words, `(?:[ \t]*[-_‐‑–—][ \t]*|[ \t]*)`) + `\b`)
	productNamePatterns.Store(name, pattern)
	return pattern
}

var productNamePatterns sync.Map

// productNameCovers reports whether text opens with the product name and the
// opening name, consumed bytes long, is only part of it.
func productNameCovers(text string, consumed int) bool {
	loc := productNamePattern().FindStringIndex(text)
	return loc != nil && loc[0] == 0 && loc[1] > consumed
}

// NamedOnlyInProductName reports whether the persona's names occur in text
// only inside the product name. A name that contains the product name, such
// as one that is the product name or goes on past it, is still its own name.
func (r *Roster) NamedOnlyInProductName(text, personaID string) bool {
	if r == nil {
		return false
	}
	pattern, productName := productNamePattern(), config.CurrentProduct().Name
	if !pattern.MatchString(text) {
		return false
	}
	var names []string
	for _, entry := range r.names {
		if entry.personaID == personaID {
			names = append(names, mentionWords(entry.value))
		}
	}
	mentioned := func(s string) bool {
		haystack := mentionWords(s)
		for _, name := range names {
			if strings.Contains(haystack, name) {
				return true
			}
		}
		return false
	}
	canonical := pattern.ReplaceAllLiteralString(text, productName)
	if !mentioned(canonical) {
		return false
	}
	product, haystack := mentionWords(productName), mentionWords(canonical)
	for _, name := range names {
		if strings.Contains(name, product) && strings.Contains(haystack, name) {
			return false
		}
	}
	for _, segment := range pattern.Split(text, -1) {
		if mentioned(segment) {
			return false
		}
	}
	return true
}
