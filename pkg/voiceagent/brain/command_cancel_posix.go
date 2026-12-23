//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package brain

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// shellNote is added to the run_command description the model reads.
const shellNote = ""

func shellCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", command)
}

// configureCommandCancellation places the shell and its descendants in a new
// process group so a context timeout stops the whole tool command, not just the
// parent shell.
func configureCommandCancellation(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		// SIGKILL is deliberate: tool timeouts are hard sandbox bounds, and a
		// SIGTERM grace period would let uncooperative descendants exceed them.
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

func commandSignal(state *os.ProcessState) string {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return status.Signal().String()
	}
	return ""
}
