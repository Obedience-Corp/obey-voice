// Package procalive reports whether a process is running.
package procalive

import (
	"errors"

	"golang.org/x/sys/windows"
)

// Running reports whether pid is a live process, whoever owns it.
func Running(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(process)
	// An exited process stays openable while anyone holds a handle to it.
	state, err := windows.WaitForSingleObject(process, 0)
	return err == nil && state == uint32(windows.WAIT_TIMEOUT)
}
