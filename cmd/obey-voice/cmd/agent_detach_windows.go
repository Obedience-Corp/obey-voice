//go:build !integration && windows

package cmd

import "os/exec"

// detach does nothing: there is no agent socket on Windows yet, so the chat
// command never starts an agent there.
func detach(*exec.Cmd) {}
