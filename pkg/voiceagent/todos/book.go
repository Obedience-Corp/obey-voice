package todos

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// File is where a session's lists are kept: next to its sessions/<id>.json.
func File(sessionsDir, sessionID string) (string, error) {
	if sessionID == "" || strings.ContainsAny(sessionID, `/\`) || strings.Contains(sessionID, "..") {
		return "", fmt.Errorf("todos: invalid session id %q", sessionID)
	}
	return filepath.Join(sessionsDir, sessionID+".todos.json"), nil
}

// SaveError reports a change kept in memory that could not be written.
type SaveError struct{ Err error }

func (e *SaveError) Error() string { return "todos: save: " + e.Err.Error() }
func (e *SaveError) Unwrap() error { return e.Err }

// Book is one session's lists, one per persona. With a path it is written
// atomically after every change; without one it lives in memory only.
type Book struct {
	mu    sync.Mutex
	path  string
	lists map[string][]Item
}

type bookFile struct {
	Lists map[string][]Item `json:"lists"`
}

// Open reads the lists saved at path. A missing file, or no path, is a book
// of empty lists. A file that cannot be read gives an empty book and the
// error; the next change overwrites it.
func Open(path string) (*Book, error) {
	b := &Book{path: path, lists: map[string][]Item{}}
	if path == "" {
		return b, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return b, fmt.Errorf("todos: read %s: %w", path, err)
	}
	var f bookFile
	if err := json.Unmarshal(data, &f); err != nil {
		return b, fmt.Errorf("todos: read %s: %w", path, err)
	}
	for persona, items := range f.Lists {
		if len(items) > 0 {
			b.lists[persona] = items
		}
	}
	return b, nil
}

// Items is persona's list.
func (b *Book) Items(persona string) []Item {
	b.mu.Lock()
	defer b.mu.Unlock()
	return clone(b.lists[persona])
}

// Apply changes persona's list and saves the book. A refused change returns
// the list as it was and the reason. A change that could not be saved is
// kept and returned with a *SaveError.
func (b *Book) Apply(persona string, action Action, text, ref string) ([]Item, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	items, err := Apply(b.lists[persona], action, text, ref)
	if err != nil {
		return clone(items), err
	}
	if len(items) == 0 {
		delete(b.lists, persona)
	} else {
		b.lists[persona] = items
	}
	if err := b.save(); err != nil {
		return clone(items), &SaveError{Err: err}
	}
	return clone(items), nil
}

// Clear empties every list and removes the file.
func (b *Book) Clear() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lists = map[string][]Item{}
	if b.path == "" {
		return nil
	}
	if err := os.Remove(b.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("todos: remove %s: %w", b.path, err)
	}
	return nil
}

func (b *Book) save() error {
	if b.path == "" {
		return nil
	}
	if len(b.lists) == 0 {
		if err := os.Remove(b.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(bookFile{Lists: b.lists}, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(b.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(b.path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, b.path)
}
