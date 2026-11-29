package todo

import (
	"os"
	"path/filepath"
	"testing"
)

const sample = `# Things

Notes the app does not understand.
- [ ] buy milk
* [X] call the vet
  - [ ] nested, kept as written
- [ ]
+ [ ] milk the cow
trailing text`

func TestParseRoundTripsUntouchedFile(t *testing.T) {
	for _, data := range []string{sample, sample + "\n", "", "\n", "a\r\n- [ ] b\r\n"} {
		if got := string(Parse([]byte(data)).Bytes()); got != data {
			t.Errorf("round trip changed %q to %q", data, got)
		}
	}
}

func TestOpenItemsAreTopLevelChecklistLines(t *testing.T) {
	open := Parse([]byte(sample)).Open()
	want := []Match{{1, "buy milk"}, {2, "milk the cow"}}
	if len(open) != len(want) || open[0] != want[0] || open[1] != want[1] {
		t.Fatalf("open = %+v, want %+v", open, want)
	}
}

func TestEditsKeepUnrecognisedLines(t *testing.T) {
	l := Parse([]byte(sample + "\n"))
	l.Add("  pay   rent ")
	if err := l.Done(1); err != nil {
		t.Fatal(err)
	}
	if err := l.Remove(1); err != nil {
		t.Fatal(err)
	}
	want := `# Things

Notes the app does not understand.
- [x] buy milk
* [X] call the vet
  - [ ] nested, kept as written
- [ ]
- [ ] pay rent
trailing text
`
	if got := string(l.Bytes()); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestAddToFileWithoutItems(t *testing.T) {
	for in, want := range map[string]string{
		"":                      "- [ ] buy milk\n",
		"# Todo":                "# Todo\n- [ ] buy milk\n",
		"# Todo\n":              "# Todo\n- [ ] buy milk\n",
		"- [x] done\r\nend\r\n": "- [x] done\r\n- [ ] buy milk\r\nend\r\n",
	} {
		l := Parse([]byte(in))
		l.Add("buy milk")
		if got := string(l.Bytes()); got != want {
			t.Errorf("add to %q = %q, want %q", in, got, want)
		}
	}
}

func TestResolve(t *testing.T) {
	l := Parse([]byte("- [ ] buy milk\n- [x] buy bread\n- [ ] milk the cow\n- [ ] Buy Milk.\n- [ ] call the vet\n"))
	for ref, want := range map[string][]int{
		"2":         {2},
		"#4":        {4},
		"9":         nil,
		"0":         nil,
		"buy milk":  {1, 3},
		"milk":      {1, 2, 3},
		"VET":       {4},
		"bread":     nil,
		"call  the": {4},
		"":          nil,
	} {
		got := l.Resolve(ref)
		if len(got) != len(want) {
			t.Errorf("resolve %q = %+v, want numbers %v", ref, got, want)
			continue
		}
		for i := range got {
			if got[i].Number != want[i] {
				t.Errorf("resolve %q = %+v, want numbers %v", ref, got, want)
			}
		}
	}
}

func TestUpdateSeesOutsideEditsAndWritesAtomically(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conf", "todo.md")
	if l, err := Read(path); err != nil || len(l.Open()) != 0 {
		t.Fatalf("missing file: %v %+v", err, l)
	}
	if _, err := Update(path, func(l *List) (bool, error) { l.Add("buy milk"); return true, nil }); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("created file: %v %v", err, info)
	}

	if err := os.WriteFile(path, []byte("Shopping\n- [ ] buy milk\n- [ ] eggs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := Update(path, func(l *List) (bool, error) { return true, l.Done(2) })
	if err != nil {
		t.Fatal(err)
	}
	if open := l.Open(); len(open) != 1 || open[0].Text != "buy milk" {
		t.Fatalf("open after outside edit = %+v", open)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "Shopping\n- [ ] buy milk\n- [x] eggs\n" {
		t.Fatalf("file = %q", data)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v, want the file's own", info.Mode().Perm())
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("temp files left behind: %v", entries)
	}
}

func TestUpdateWithoutChangeLeavesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "todo.md")
	if err := os.WriteFile(path, []byte("- [ ] a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)
	if _, err := Update(path, func(l *List) (bool, error) { l.Add("b"); return false, nil }); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	after, _ := os.Stat(path)
	if string(data) != "- [ ] a\n" || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("an unchanged update wrote %q", data)
	}
}
