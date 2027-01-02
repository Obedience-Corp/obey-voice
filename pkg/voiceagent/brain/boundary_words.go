package brain

import (
	"strings"
	"unicode"
)

// commandWord is one word of a shell command. partial marks the start of a
// quoted path cut at its first space, which is no path of its own.
type commandWord struct {
	text    string
	partial bool
}

func separatesWords(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune(";|&()<>=`", r)
}

// commandWords splits a command the way a shell does: on whitespace and
// operators outside quotes, with quotes and escapes removed. A word that had a
// separator quoted inside it is given whole, for "My Folder/a", and again in
// pieces, for sh -c "cat /x".
func commandWords(command string) []commandWord {
	var words []commandWord
	var word strings.Builder
	quote, whole := rune(0), false
	end := func() {
		text := word.String()
		word.Reset()
		if text == "" {
			whole = false
			return
		}
		words = append(words, commandWord{text: text})
		if whole {
			rooted := startsPath(text)
			for i, piece := range strings.FieldsFunc(text, separatesWords) {
				if piece = strings.Trim(piece, `"'`); piece != "" {
					words = append(words, commandWord{text: piece, partial: rooted && i == 0})
				}
			}
		}
		whole = false
	}
	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '\\' && shellEscapes && quote != '\'' && i+1 < len(runes) {
			next := runes[i+1]
			if quote == 0 || strings.ContainsRune("\"\\$`\n", next) {
				i++
				if next != '\n' {
					whole = whole || separatesWords(next)
					word.WriteRune(next)
				}
				continue
			}
		}
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote == 0 && (r == '"' || r == '\''):
			quote = r
		case quote == 0 && separatesWords(r):
			end()
		default:
			whole = whole || (quote != 0 && separatesWords(r))
			word.WriteRune(r)
		}
	}
	end()
	return words
}

// startsPath reports a word that is a path from the root or home, in any of
// the ways a shell writes one.
func startsPath(word string) bool {
	if strings.HasPrefix(word, "~") || strings.HasPrefix(word, "$") || strings.HasPrefix(word, "%") {
		return true
	}
	return strings.HasPrefix(word, "/") || strings.HasPrefix(word, `\`) || (len(word) > 2 && word[1] == ':')
}
