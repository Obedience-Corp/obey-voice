//go:build !windows

// Package procalive reports whether a process is running.
package procalive

import (
	"errors"
	"syscall"
)

// Running reports whether pid is a live process, whoever owns it.
func Running(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
