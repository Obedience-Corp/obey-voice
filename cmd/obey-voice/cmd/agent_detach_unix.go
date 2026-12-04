//go:build !integration && !windows

package cmd

import (
	"os/exec"
	"syscall"
)

// detach gives the agent its own session: the terminal closing sends it no
// hang-up.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
