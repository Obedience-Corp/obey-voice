package brain

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/windows"
)

// shellNote is added to the run_command description the model reads.
const shellNote = " The shell is Windows PowerShell 5.1."

// shellCommand runs command in Windows PowerShell, which every supported
// Windows has. The exit code of the last program is kept because PowerShell
// otherwise reports only 0 or 1. It reads -Command as text; an encoded command
// would have its errors written as XML.
func shellCommand(ctx context.Context, command string) *exec.Cmd {
	script := "$ProgressPreference='SilentlyContinue'\n" +
		"[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false)\n" +
		command + "\n" +
		"if (-not $?) { if ($LASTEXITCODE) { exit $LASTEXITCODE }; exit 1 }"
	return exec.CommandContext(ctx, systemProgram(`WindowsPowerShell\v1.0\powershell.exe`),
		"-NoLogo", "-NoProfile", "-NonInteractive",
		"-ExecutionPolicy", "Bypass", "-Command", script)
}

func systemProgram(name string) string {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return filepath.Base(name)
	}
	return filepath.Join(dir, name)
}

// configureCommandCancellation ends the command's whole process tree. Windows
// has no process groups to signal, and killing the shell alone leaves the
// programs it started running.
func configureCommandCancellation(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		if exec.Command(systemProgram("taskkill.exe"), "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run() == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
}

func commandSignal(*os.ProcessState) string { return "" }
