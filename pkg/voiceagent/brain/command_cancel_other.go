//go:build !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris && !windows

package brain

import (
	"context"
	"os"
	"os/exec"
)

// shellNote is added to the run_command description the model reads.
const shellNote = ""

func shellCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", command)
}

// configureCommandCancellation keeps os/exec's default single-process
// cancellation on platforms without POSIX process groups.
func configureCommandCancellation(*exec.Cmd) {}

func commandSignal(*os.ProcessState) string { return "" }
