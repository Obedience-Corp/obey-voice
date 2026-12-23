//go:build !windows

package nativestderr

import (
	"testing"

	"golang.org/x/sys/unix"
)

func writeNative(t *testing.T, text string) {
	t.Helper()
	if _, err := unix.Write(unix.Stderr, []byte(text)); err != nil {
		t.Fatal(err)
	}
}
