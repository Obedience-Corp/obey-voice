package procalive

import (
	"os"
	"os/exec"
	"testing"
)

func TestRunning(t *testing.T) {
	if !Running(os.Getpid()) || Running(0) || Running(-1) {
		t.Fatal("wrong answer for this process or an invalid pid")
	}
	child := exec.Command(os.Args[0], "-test.run=^$")
	if err := child.Run(); err != nil {
		t.Fatal(err)
	}
	if Running(child.Process.Pid) {
		t.Fatal("exited process reported as running")
	}
}
