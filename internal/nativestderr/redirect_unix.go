//go:build !windows

// Package nativestderr moves the process's standard error, including writes
// made by native libraries, to another file.
package nativestderr

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// Redirect points standard error at file and returns a function that restores it.
func Redirect(file *os.File) (func(), error) {
	saved, err := unix.Dup(unix.Stderr)
	if err != nil {
		return nil, fmt.Errorf("save stderr: %w", err)
	}
	if err := unix.Dup2(int(file.Fd()), unix.Stderr); err != nil {
		_ = unix.Close(saved)
		return nil, fmt.Errorf("redirect stderr: %w", err)
	}
	return func() {
		_ = unix.Dup2(saved, unix.Stderr)
		_ = unix.Close(saved)
	}, nil
}
