//go:build !windows

package service

import (
	"os/exec"
	"syscall"
)

// Detach gives a command its own session: the terminal closing sends it no
// hang-up.
func Detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
