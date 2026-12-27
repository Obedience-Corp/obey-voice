package sentence

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

const (
	maxTokens    = 256
	maxWordRunes = 100
)

// tokenizer splits text the way uncased BERT models were trained on.
type tokenizer struct {
	ids           map[string]int64
	cls, sep, unk int64
}

func newTokenizer(path string) (*tokenizer, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	t := &tokenizer{ids: make(map[string]int64, 31000)}
	lines := bufio.NewScanner(f)
	for n := int64(0); lines.Scan(); n++ {
		t.ids[lines.Text()] = n
	}
	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	for word, id := range map[string]*int64{"[CLS]": &t.cls, "[SEP]": &t.sep, "[UNK]": &t.unk} {
		n, ok := t.ids[word]
		if !ok {
			return nil, fmt.Errorf("%s has no %s", path, word)
		}
		*id = n
	}
	return t, nil
}

// encode gives at most maxTokens ids, the marks at both ends included.
func (t *tokenizer) encode(text string) []int64 {
	ids := []int64{t.cls}
	for _, word := range words(text) {
		ids = append(ids, t.pieces(word)...)
		if len(ids) >= maxTokens-1 {
			ids = ids[:maxTokens-1]
			break
		}
	}
	return append(ids, t.sep)
}

// pieces splits a word into the longest parts the vocabulary has.
func (t *tokenizer) pieces(word string) []int64 {
	runes := []rune(word)
	if len(runes) > maxWordRunes {
		return []int64{t.unk}
	}
	var ids []int64
	for start := 0; start < len(runes); {
		end, id, found := len(runes), int64(0), false
		for ; end > start; end-- {
			piece := string(runes[start:end])
			if start > 0 {
				piece = "##" + piece
			}
			if id, found = t.ids[piece]; found {
				break
			}
		}
		if !found {
			return []int64{t.unk}
		}
		ids = append(ids, id)
		start = end
	}
	return ids
}

// words lowercases text, drops accents, and splits it at spaces, around
// punctuation, and around each Chinese character.
func words(text string) []string {
	var b strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(text)) {
		switch {
		case unicode.IsSpace(r):
			b.WriteByte(' ')
		case r == 0 || r == unicode.ReplacementChar || unicode.Is(unicode.C, r) || unicode.Is(unicode.Mn, r):
		case alone(r):
			b.WriteByte(' ')
			b.WriteRune(r)
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return strings.Fields(b.String())
}

func alone(r rune) bool {
	if r < unicode.MaxASCII {
		return r > ' ' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}
	return unicode.IsPunct(r) || unicode.Is(unicode.Han, r)
}
