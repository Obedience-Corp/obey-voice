package service

import "os/exec"

// Detach does nothing: nothing is left running on Windows yet.
func Detach(*exec.Cmd) {}
