// Package todos keeps a persona's working checklist for one conversation
// session: short-lived items, each pending, in progress or completed, with at
// most one in progress.
package todos

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Status is where an item stands.
type Status string

const (
	Pending    Status = "pending"
	InProgress Status = "in_progress"
	Completed  Status = "completed"
)

// Item is one entry of a list.
type Item struct {
	Text   string `json:"text"`
	Status Status `json:"status"`
}

// Action is a change to a list.
type Action string

const (
	Add    Action = "add"
	Start  Action = "start"
	Done   Action = "done"
	Remove Action = "remove"
)

// A list holds at most MaxItems items of at most MaxTextLen characters, so a
// model that keeps adding cannot fill its context with the list.
const (
	MaxItems   = 20
	MaxTextLen = 200
)

// AmbiguousError reports words that match more than one item. Nothing was
// changed.
type AmbiguousError struct {
	Ref     string
	Matches []int
	Items   []Item
}

func (e *AmbiguousError) Error() string {
	parts := make([]string, len(e.Matches))
	for i, n := range e.Matches {
		parts[i] = fmt.Sprintf("%d. %s", n+1, e.Items[n].Text)
	}
	return fmt.Sprintf("%q matches more than one item (%s); nothing changed, name one by its number", e.Ref, strings.Join(parts, "; "))
}

// Apply returns items after action. text is what add puts on the list; ref
// names the item start, done and remove act on, by its number or its words.
// On an error items is returned unchanged.
func Apply(items []Item, action Action, text, ref string) ([]Item, error) {
	if action == Add {
		text = strings.Join(strings.Fields(text), " ")
		if text == "" {
			return items, errors.New("add needs text")
		}
		if utf8.RuneCountInString(text) > MaxTextLen {
			return items, fmt.Errorf("the item is longer than %d characters; nothing changed, shorten it", MaxTextLen)
		}
		want := normalize(text)
		for i, item := range items {
			if normalize(item.Text) == want {
				return items, fmt.Errorf("that is already item %d; nothing changed", i+1)
			}
		}
		if len(items) >= MaxItems {
			return items, fmt.Errorf("the list already has %d items; nothing changed, remove one first", MaxItems)
		}
		return append(clone(items), Item{Text: text, Status: Pending}), nil
	}
	switch action {
	case Start, Done, Remove:
	default:
		return items, fmt.Errorf("unknown action %q; use add, start, done or remove", action)
	}
	if strings.TrimSpace(ref) == "" {
		return items, fmt.Errorf("%s needs item", action)
	}
	matches := Resolve(items, ref)
	switch len(matches) {
	case 0:
		return items, fmt.Errorf("no item matches %q; nothing changed", ref)
	case 1:
	default:
		return items, &AmbiguousError{Ref: ref, Matches: matches, Items: items}
	}
	n := matches[0]
	out := clone(items)
	switch action {
	case Start:
		for i := range out {
			if out[i].Status == InProgress {
				out[i].Status = Pending
			}
		}
		out[n].Status = InProgress
	case Done:
		out[n].Status = Completed
	case Remove:
		out = append(out[:n], out[n+1:]...)
	}
	return out, nil
}

// Resolve finds the items ref names: a number counting from 1, written as
// "2", "#2", "2." or "2)", or words. Words equal to one item, case and spacing
// aside, name that item; otherwise they name every item containing them.
func Resolve(items []Item, ref string) []int {
	trimmed := strings.TrimPrefix(strings.TrimSpace(ref), "#")
	trimmed = strings.TrimRight(trimmed, ".)")
	if n, err := strconv.Atoi(trimmed); err == nil {
		if n >= 1 && n <= len(items) {
			return []int{n - 1}
		}
		return nil
	}
	want := normalize(ref)
	if want == "" {
		return nil
	}
	var equal, containing []int
	for i, item := range items {
		got := normalize(item.Text)
		if got == want {
			equal = append(equal, i)
		}
		if strings.Contains(got, want) {
			containing = append(containing, i)
		}
	}
	if len(equal) > 0 {
		return equal
	}
	return containing
}

// Format is items as numbered lines: "[x]" completed, "[>]" in progress,
// "[ ]" pending.
func Format(items []Item) string {
	lines := make([]string, len(items))
	for i, item := range items {
		lines[i] = fmt.Sprintf("%d. %s %s", i+1, Mark(item.Status), item.Text)
	}
	return strings.Join(lines, "\n")
}

// Mark is the checkbox Format draws for status.
func Mark(status Status) string {
	switch status {
	case Completed:
		return "[x]"
	case InProgress:
		return "[>]"
	}
	return "[ ]"
}

func clone(items []Item) []Item {
	return append([]Item(nil), items...)
}

func normalize(s string) string {
	return strings.Trim(strings.Join(strings.Fields(strings.ToLower(s)), " "), `.,!?;:"'`)
}
