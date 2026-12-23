package nativestderr

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedirectAndRestore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stderr.log")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	restore, err := Redirect(file)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(os.Stderr, "from go")
	writeNative(t, "from native\n")
	restore()
	fmt.Fprintln(os.Stderr, "after")
	writeNative(t, "native after\n")
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "from go") || !strings.Contains(string(got), "from native") || strings.Contains(string(got), "after") {
		t.Fatalf("redirected output %q", got)
	}
}
