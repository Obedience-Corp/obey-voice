//go:build !windows

package localsocket

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func short(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ls")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestFit(t *testing.T) {
	if got := Fit("/run/a.sock", "name", "b.sock"); got != "/run/a.sock" {
		t.Errorf("a path that fits became %s", got)
	}
	got := Fit("/"+strings.Repeat("x", 100), "name", "b.sock")
	if len(got) > longest || filepath.Base(got) != "b.sock" {
		t.Errorf("one that does not became %s", got)
	}
}

func TestListen(t *testing.T) {
	path := filepath.Join(short(t), "in", "a.sock")
	if _, err := Dial(t.Context(), path); !errors.Is(err, ErrNobody) {
		t.Fatalf("nobody there: %v", err)
	}
	first, err := Listen(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(t.Context(), path); !errors.Is(err, ErrTaken) {
		t.Fatalf("a second: %v", err)
	}
	// A program that dies leaves its socket behind.
	first.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = first.Close()
	again, err := Listen(t.Context(), path)
	if err != nil || !Answers(path) {
		t.Fatalf("over one left behind: %v", err)
	}
	_ = again.Close()
}

func TestADirectoryOthersCanReachIsRefused(t *testing.T) {
	dir := short(t)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(t.Context(), filepath.Join(dir, "a.sock")); err == nil {
		t.Fatal("listening where others can connect")
	}
}
