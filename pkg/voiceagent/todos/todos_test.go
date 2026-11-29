package todos

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func list(texts ...string) []Item {
	var items []Item
	for _, text := range texts {
		items = append(items, Item{Text: text, Status: Pending})
	}
	return items
}

func mustApply(t *testing.T, items []Item, action Action, text, ref string) []Item {
	t.Helper()
	out, err := Apply(items, action, text, ref)
	if err != nil {
		t.Fatalf("%s %q %q: %v", action, text, ref, err)
	}
	return out
}

func TestStartKeepsOneItemInProgress(t *testing.T) {
	items := list("read the notes", "write the summary", "reply")
	items = mustApply(t, items, Start, "", "1")
	items = mustApply(t, items, Start, "", "summary")
	want := []Item{{"read the notes", Pending}, {"write the summary", InProgress}, {"reply", Pending}}
	if !reflect.DeepEqual(items, want) {
		t.Fatalf("items = %+v, want %+v", items, want)
	}
	items = mustApply(t, items, Done, "", "2")
	items = mustApply(t, items, Start, "", "3")
	want = []Item{{"read the notes", Pending}, {"write the summary", Completed}, {"reply", InProgress}}
	if !reflect.DeepEqual(items, want) {
		t.Fatalf("items = %+v, want %+v", items, want)
	}
}

func TestAddAndRemove(t *testing.T) {
	items := mustApply(t, nil, Add, "  read   the notes ", "")
	items = mustApply(t, items, Add, "reply", "")
	items = mustApply(t, items, Remove, "", "read the notes")
	if !reflect.DeepEqual(items, list("reply")) {
		t.Fatalf("items = %+v", items)
	}
}

func TestAmbiguousItemChangesNothing(t *testing.T) {
	items := list("read the notes", "reply", "read the mail")
	for _, action := range []Action{Start, Done, Remove} {
		out, err := Apply(items, action, "", "read")
		var amb *AmbiguousError
		if !errors.As(err, &amb) || !reflect.DeepEqual(amb.Matches, []int{0, 2}) {
			t.Fatalf("%s: err = %v", action, err)
		}
		if !strings.Contains(err.Error(), "1. read the notes; 3. read the mail") || !reflect.DeepEqual(out, items) {
			t.Fatalf("%s: err %q, items %+v", action, err, out)
		}
	}
}

func TestRefusals(t *testing.T) {
	items := list("reply")
	for name, tc := range map[string]struct {
		action    Action
		text, ref string
	}{
		"add without text":  {Add, " ", ""},
		"done without item": {Done, "", ""},
		"no such number":    {Start, "", "4"},
		"no such words":     {Remove, "", "bread"},
		"unknown action":    {"clear", "", "1"},
		"same item again":   {Add, "Reply.", ""},
		"item too long":     {Add, strings.Repeat("a", MaxTextLen+1), ""},
	} {
		if out, err := Apply(items, tc.action, tc.text, tc.ref); err == nil || !reflect.DeepEqual(out, items) {
			t.Errorf("%s: err %v, items %+v", name, err, out)
		}
	}
}

func TestResolve(t *testing.T) {
	items := list("buy milk", "milk the cow", "Buy Milk.", "call the vet")
	for ref, want := range map[string][]int{
		"2": {1}, "#4": {3}, "9": nil, "0": nil, "1.": {0}, "3)": {2}, " #2. ": {1},
		"buy milk": {0, 2}, "milk": {0, 1, 2}, "VET": {3}, "": nil,
	} {
		if got := Resolve(items, ref); !reflect.DeepEqual(got, want) {
			t.Errorf("resolve %q = %v, want %v", ref, got, want)
		}
	}
}

func TestFormat(t *testing.T) {
	got := Format([]Item{{"a", Completed}, {"b", InProgress}, {"c", Pending}})
	if got != "1. [x] a\n2. [>] b\n3. [ ] c" {
		t.Fatalf("format = %q", got)
	}
}

func TestBookKeepsAListPerPersonaAndRestores(t *testing.T) {
	path, err := File(t.TempDir(), "session-1")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Apply("first", Add, "read the notes", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Apply("second", Add, "check the weather", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Apply("first", Start, "", "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Apply("second", Done, "", "read"); err == nil {
		t.Fatal("one persona's words reached another persona's list")
	}

	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Items("first"); !reflect.DeepEqual(got, []Item{{"read the notes", InProgress}}) {
		t.Fatalf("first = %+v", got)
	}
	if got := again.Items("second"); !reflect.DeepEqual(got, list("check the weather")) {
		t.Fatalf("second = %+v", got)
	}
	if err := again.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cleared book left its file: %v", err)
	}
}

func TestBookOpensEmptyWithoutAFile(t *testing.T) {
	for _, path := range []string{"", filepath.Join(t.TempDir(), "none.todos.json")} {
		b, err := Open(path)
		if err != nil || len(b.Items("first")) != 0 {
			t.Fatalf("open %q: %v %+v", path, err, b.Items("first"))
		}
	}
	bad := filepath.Join(t.TempDir(), "bad.todos.json")
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := Open(bad); err == nil || b == nil || len(b.Items("first")) != 0 {
		t.Fatalf("unreadable file: %v", err)
	}
}

func TestBookRemovesTheFileWhenEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.todos.json")
	b, _ := Open(path)
	if _, err := b.Apply("first", Add, "reply", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Apply("first", Remove, "", "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("empty book kept its file: %v", err)
	}
}

func TestFileRejectsPathsInSessionIDs(t *testing.T) {
	for _, id := range []string{"", "../x", "a/b", `a\b`} {
		if _, err := File("dir", id); err == nil {
			t.Errorf("File accepted %q", id)
		}
	}
}

// "1." is item 1, not words matching an item that contains "1".
func TestNumberWithPeriodNamesTheNumberedItem(t *testing.T) {
	items := mustApply(t, list("buy milk", "call the vet", "book 1 table"), Done, "", "1.")
	if items[0].Status != Completed || items[2].Status != Pending {
		t.Fatalf("items = %+v", items)
	}
}

func TestListIsCapped(t *testing.T) {
	var items []Item
	for i := range MaxItems {
		items = mustApply(t, items, Add, fmt.Sprintf("step %d", i), "")
	}
	if out, err := Apply(items, Add, "one more", ""); err == nil || len(out) != MaxItems {
		t.Fatalf("add past the cap: err %v, %d items", err, len(out))
	}
}
