// Package summon decides whether a finalized transcript addresses the agent by
// name. It is the STT-side half of name summon (design D5 / R2): an exact-match
// table over the persona's display name and its aliases, never a model. The
// cost of that choice is honest — the decision lands only after the sentence is
// over, and a wake-word model is the follow-up, not this.
//
// Gate and Matcher are the part meant for programs that embed the voice
// agent: one agent, one set of names. Roster, ExactControl and the mention
// resolvers serve obey-voice's own routing between several personas; they are
// exported because that routing lives in other packages of this module, not
// as a surface for other modules to build on.
package summon

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// defaultFillers are the throwaway words people put in front of a name.
var defaultFillers = []string{"hey", "ok", "okay", "hi", "hello", "yo"}

// DefaultFillers returns the fillers a matcher accepts unless it is given its
// own. It is a copy: another package cannot change what every matcher in the
// process answers to.
func DefaultFillers() []string {
	return slices.Clone(defaultFillers)
}

// nameBoundary is the punctuation that may close a name. Anything else glued to
// it is a different word: "obeying the rules" is not an address.
const nameBoundary = ",.!?:;"

// Matcher answers whether an utterance opens with one of the agent's names.
// The zero value never matches, which is the safe direction: a persona with no
// display name must not turn every utterance in the room into a summon.
type Matcher struct {
	// names is normalized and sorted longest first, so "uncle fu" is tried
	// before the "uncle" that is also derived from it.
	names []string
	// fillers replaces defaultFillers when set, normalized like names.
	fillers []string
}

// NewMatcher builds the table for agentName plus aliases. A multi-word display
// name also answers to its first word (R2): people address "Uncle Fu" as
// "Uncle". Names are lowercased, internal whitespace collapsed, and duplicates
// dropped.
func NewMatcher(agentName string, aliases []string) Matcher {
	candidates := make([]string, 0, len(aliases)+2)
	candidates = append(candidates, agentName)
	if words := strings.Fields(agentName); len(words) > 1 {
		candidates = append(candidates, words[0])
	}
	candidates = append(candidates, aliases...)

	var names []string
	for _, candidate := range candidates {
		name := normalizeName(candidate)
		if name == "" || slices.Contains(names, name) {
			continue
		}
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b))
	})
	return Matcher{names: names}
}

// WithFillers returns a copy of m that accepts these words in front of a name
// instead of the default list, for a product in another language or one that
// wants none. An empty list means a name must open the utterance bare.
func (m Matcher) WithFillers(fillers []string) Matcher {
	m.fillers = make([]string, 0, len(fillers))
	for _, filler := range fillers {
		if word := normalizeName(filler); word != "" && !slices.Contains(m.fillers, word) {
			m.fillers = append(m.fillers, word)
		}
	}
	return m
}

// normalizeName is the spelling used by both the single-persona matcher and
// the roster resolver. Names are deliberately normalized only for comparison;
// the resolver always returns the transcript's original remainder.
func normalizeName(name string) string {
	return strings.Join(strings.Fields(strings.ToLower(name)), " ")
}

// Names reports the wake words in match order (longest first), for the activity
// panel and the tests.
func (m Matcher) Names() []string {
	return slices.Clone(m.names)
}

// Addressed reports whether text opens with one of the agent's names, allowing
// a single leading filler. Case-insensitive; leading punctuation and quotes are
// ignored so a transcriber's opening quote cannot hide the name.
func (m Matcher) Addressed(text string) bool {
	if len(m.names) == 0 {
		return false
	}
	body := trimLead(strings.ToLower(text))
	if body == "" {
		return false
	}
	if m.startsWithName(body) {
		return true
	}
	// Exactly one filler, and nothing else, may stand in front of the name:
	// "hey obey" addresses the agent, "hey there obey" is talk about it.
	fillers := defaultFillers
	if m.fillers != nil {
		fillers = m.fillers
	}
	rest, ok := cutFiller(body, fillers)
	return ok && m.startsWithName(rest)
}

// Request returns what text asks for once an opening name, and the one filler
// allowed in front of it, are taken off: "Hey Nora, start over" is "start
// over". Text that does not open with a name comes back as it was, less its
// surrounding space. The result is lower case, for matching against commands.
func (m Matcher) Request(text string) string {
	body := trimLead(strings.ToLower(text))
	after := func(body string) (string, bool) {
		for _, name := range m.names {
			if consumed, ok := matchPrefix(body, name); ok {
				return strings.TrimSpace(trimLead(body[consumed:])), true
			}
		}
		return "", false
	}
	if rest, ok := after(body); ok {
		return rest
	}
	fillers := defaultFillers
	if m.fillers != nil {
		fillers = m.fillers
	}
	if rest, ok := cutFiller(body, fillers); ok {
		if rest, ok := after(rest); ok {
			return rest
		}
	}
	return strings.TrimSpace(strings.ToLower(text))
}

// onlyName reports whether text is one of the names and nothing more, with at
// most one filler in front: "Juno.", "Hey Juno?". It is the wake word said by
// itself, with the request still to come.
func (m Matcher) onlyName(text string) bool {
	body := trimLead(strings.ToLower(text))
	alone := func(body string) bool {
		for _, name := range m.names {
			if consumed, ok := matchPrefix(body, name); ok && trimLead(body[consumed:]) == "" {
				return true
			}
		}
		return false
	}
	if alone(body) {
		return true
	}
	fillers := defaultFillers
	if m.fillers != nil {
		fillers = m.fillers
	}
	rest, ok := cutFiller(body, fillers)
	return ok && alone(rest)
}

func (m Matcher) startsWithName(body string) bool {
	for _, name := range m.names {
		if _, ok := matchPrefix(body, name); ok {
			return true
		}
	}
	return false
}

// cutFiller removes one leading filler and returns what follows. The filler
// must be a word of its own — "hidden" does not begin with the filler "hi".
func cutFiller(body string, fillers []string) (string, bool) {
	for _, filler := range fillers {
		consumed, ok := matchPrefix(body, normalizeName(filler))
		if !ok || consumed == len(body) {
			continue
		}
		return trimLead(body[consumed:]), true
	}
	return "", false
}

// closesName reports whether rest starts with something that ends the word
// before it.
func closesName(rest string) bool {
	r, _ := utf8.DecodeRuneInString(rest)
	if unicode.IsSpace(r) || strings.ContainsRune(nameBoundary, r) {
		return true
	}
	// Keep apostrophes attached to a word ("Santa's" is not an address), but
	// accept the other Unicode punctuation that speech transcripts commonly
	// use as a vocative boundary, such as an em dash or full-width comma.
	return unicode.IsPunct(r) && r != '\'' && r != '’' && r != 'ʼ'
}

// trimLead drops leading space, punctuation and symbols — quotes, dashes, the
// comma after a filler — so the name can be compared against the first word.
func trimLead(s string) string {
	return strings.TrimLeftFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
	})
}
