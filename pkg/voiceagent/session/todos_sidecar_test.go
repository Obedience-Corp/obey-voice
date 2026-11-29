package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/todos"
)

// A session's persona todo lists sit beside it: they are not listed as a
// session, and deleting the session deletes them.
func TestTodoListsSitBesideTheirSession(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	s := New("ollama", "m")
	if err := store.Save(s, []brain.Turn{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatal(err)
	}
	path, err := todos.File(dir, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	book, _ := todos.Open(path)
	if _, err := book.Apply("first", todos.Add, "read the notes", ""); err != nil {
		t.Fatal(err)
	}
	if sessions := listIn(dir); len(sessions) != 1 || sessions[0].ID != s.ID {
		t.Fatalf("listed %+v, want only the session", sessions)
	}
	if err := store.Delete(s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("todo lists outlived their session: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left behind: %v", filepath.Join(dir, entries[0].Name()))
	}
}
