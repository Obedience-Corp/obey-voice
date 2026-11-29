// Package todo reads and edits a plain markdown checklist ("- [ ] buy milk",
// "- [x] call the vet"). Only top-level checklist lines are items; every other
// line is kept exactly as it was written.
package todo

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var itemLine = regexp.MustCompile(`^[-*+] \[([ xX])\] (.*\S.*?)\r?$`)

// Item is one checklist line.
type Item struct {
	Text string
	Done bool
	line int
}

// Match is an open item and its number in the open list, counting from 1.
type Match struct {
	Number int
	Text   string
}

// List is a checklist file as read, ready to be edited and written back.
type List struct {
	lines    []string
	trailing bool
	items    []Item
}

// Parse reads a checklist from data.
func Parse(data []byte) *List {
	l := &List{}
	text := string(data)
	if text == "" {
		return l
	}
	l.trailing = strings.HasSuffix(text, "\n")
	l.lines = strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	l.index()
	return l
}

func (l *List) index() {
	l.items = l.items[:0]
	for i, line := range l.lines {
		if m := itemLine.FindStringSubmatch(line); m != nil {
			l.items = append(l.items, Item{Text: strings.TrimSpace(m[2]), Done: m[1] != " ", line: i})
		}
	}
}

// Bytes is the checklist as it would be written.
func (l *List) Bytes() []byte {
	if len(l.lines) == 0 {
		return nil
	}
	out := strings.Join(l.lines, "\n")
	if l.trailing {
		out += "\n"
	}
	return []byte(out)
}

// Open is the items not yet ticked off, in file order.
func (l *List) Open() []Match {
	var out []Match
	for _, item := range l.items {
		if !item.Done {
			out = append(out, Match{Number: len(out) + 1, Text: item.Text})
		}
	}
	return out
}

// Add appends an open item after the last checklist line, or at the end of
// the file when it has none, and returns the text as written.
func (l *List) Add(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	line := "- [ ] " + text
	at := len(l.lines)
	if n := len(l.items); n > 0 {
		at = l.items[n-1].line + 1
	}
	if at > 0 && strings.HasSuffix(l.lines[at-1], "\r") {
		line += "\r"
	}
	l.lines = append(l.lines[:at], append([]string{line}, l.lines[at:]...)...)
	if at == len(l.lines)-1 {
		l.trailing = true
	}
	l.index()
	return text
}

// Resolve finds the open items ref names: a number from Open, or text. Text
// equal to one item, case and spacing aside, names that item; otherwise it
// names every item containing it.
func (l *List) Resolve(ref string) []Match {
	open := l.Open()
	if n, ok := Number(ref); ok {
		if n >= 1 && n <= len(open) {
			return []Match{open[n-1]}
		}
		return nil
	}
	want := normalize(ref)
	if want == "" {
		return nil
	}
	var equal, containing []Match
	for _, m := range open {
		got := normalize(m.Text)
		if got == want {
			equal = append(equal, m)
		}
		if strings.Contains(got, want) {
			containing = append(containing, m)
		}
	}
	if len(equal) > 0 {
		return equal
	}
	return containing
}

// Number reads ref as an item number: "3" or "#3".
func Number(ref string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(ref), "#"))
	return n, err == nil
}

// Done ticks off open item number n.
func (l *List) Done(n int) error {
	item, err := l.open(n)
	if err != nil {
		return err
	}
	line := l.lines[item.line]
	l.lines[item.line] = line[:2] + "[x]" + line[5:]
	l.index()
	return nil
}

// Remove deletes the line of open item number n.
func (l *List) Remove(n int) error {
	item, err := l.open(n)
	if err != nil {
		return err
	}
	l.lines = append(l.lines[:item.line], l.lines[item.line+1:]...)
	if len(l.lines) == 0 {
		l.trailing = false
	}
	l.index()
	return nil
}

func (l *List) open(n int) (Item, error) {
	count := 0
	for _, item := range l.items {
		if item.Done {
			continue
		}
		count++
		if count == n {
			return item, nil
		}
	}
	return Item{}, fmt.Errorf("todo: no open item %d", n)
}

func normalize(s string) string {
	return strings.Trim(strings.Join(strings.Fields(strings.ToLower(s)), " "), `.,!?;:"'`)
}

var mu sync.Mutex

// Load reads the checklist at path. A missing file is an empty list.
func Load(path string) (*List, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &List{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("todo: read %s: %w", path, err)
	}
	return Parse(data), nil
}

// Read loads the checklist at path for a caller that changes nothing.
func Read(path string) (*List, error) {
	mu.Lock()
	defer mu.Unlock()
	return Load(path)
}

// Update reads the checklist at path, lets edit change it, and writes it back
// atomically when edit reports a change. The file is read fresh each time, so
// edits made outside the app are always seen.
func Update(path string, edit func(*List) (bool, error)) (*List, error) {
	mu.Lock()
	defer mu.Unlock()
	l, err := Load(path)
	if err != nil {
		return nil, err
	}
	changed, err := edit(l)
	if err != nil || !changed {
		return l, err
	}
	if err := writeAtomic(path, l.Bytes()); err != nil {
		return nil, err
	}
	return l, nil
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("todo: create %s: %w", dir, err)
	}
	mode := fs.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp.")
	if err != nil {
		return fmt.Errorf("todo: create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("todo: write temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("todo: close temp file: %w", err)
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return fmt.Errorf("todo: set permissions: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("todo: replace %s: %w", path, err)
	}
	return nil
}
