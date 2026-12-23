// Package nativestderr moves the process's standard error, including writes
// made by native libraries, to another file.
package nativestderr

import (
	"fmt"
	"log"
	"os"

	"golang.org/x/sys/windows"
)

// Native libraries that link a shared C runtime write through it, and each runtime
// keeps its own descriptor 2.
var runtimes = []string{"ucrtbase.dll", "msvcrt.dll"}

const (
	binaryAppend     = 0x8000 | 0x0008 // _O_BINARY | _O_APPEND
	protectFromClose = 2               // HANDLE_FLAG_PROTECT_FROM_CLOSE
)

// Redirect points standard error at file and returns a function that restores it.
func Redirect(file *os.File) (func(), error) {
	handle := windows.Handle(file.Fd())
	previousHandle, err := windows.GetStdHandle(windows.STD_ERROR_HANDLE)
	if err != nil {
		return nil, fmt.Errorf("save stderr: %w", err)
	}
	// Replacing descriptor 2 closes the handle under it, which the other
	// runtime and Go still use.
	protected := windows.SetHandleInformation(previousHandle, protectFromClose, protectFromClose) == nil
	var undo []func()
	restore := func() {
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}
		_ = windows.SetStdHandle(windows.STD_ERROR_HANDLE, previousHandle)
		if protected {
			_ = windows.SetHandleInformation(previousHandle, protectFromClose, 0)
		}
	}
	for _, name := range runtimes {
		back, err := redirectRuntime(name, handle)
		if err != nil {
			restore()
			return nil, fmt.Errorf("redirect stderr in %s: %w", name, err)
		}
		undo = append(undo, back)
	}
	if err := windows.SetStdHandle(windows.STD_ERROR_HANDLE, handle); err != nil {
		restore()
		return nil, fmt.Errorf("redirect stderr: %w", err)
	}
	previous, logged := os.Stderr, log.Writer() == os.Stderr
	os.Stderr = file
	if logged {
		log.SetOutput(file)
	}
	return func() {
		os.Stderr = previous
		if logged {
			log.SetOutput(previous)
		}
		restore()
	}, nil
}

func redirectRuntime(name string, handle windows.Handle) (func(), error) {
	dll := windows.NewLazySystemDLL(name)
	dup, dup2, closeFD, open := dll.NewProc("_dup"), dll.NewProc("_dup2"), dll.NewProc("_close"), dll.NewProc("_open_osfhandle")
	for _, proc := range []*windows.LazyProc{dup, dup2, closeFD, open} {
		if err := proc.Find(); err != nil {
			return nil, err
		}
	}
	// _open_osfhandle takes ownership, so each runtime gets its own handle.
	var owned windows.Handle
	self := windows.CurrentProcess()
	if err := windows.DuplicateHandle(self, handle, self, &owned, 0, false, windows.DUPLICATE_SAME_ACCESS); err != nil {
		return nil, err
	}
	fd, _, _ := open.Call(uintptr(owned), binaryAppend)
	if int32(fd) < 0 {
		_ = windows.CloseHandle(owned)
		return nil, fmt.Errorf("no descriptor for the file")
	}
	defer closeFD.Call(fd)
	saved, _, _ := dup.Call(2)
	if r, _, _ := dup2.Call(fd, 2); int32(r) != 0 {
		if int32(saved) >= 0 {
			_, _, _ = closeFD.Call(saved)
		}
		return nil, fmt.Errorf("descriptor 2 could not be replaced")
	}
	return func() {
		if int32(saved) >= 0 {
			_, _, _ = dup2.Call(saved, 2)
			_, _, _ = closeFD.Call(saved)
		}
	}, nil
}
