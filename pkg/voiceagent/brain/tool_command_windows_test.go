package brain

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

func TestRunCommandUsesPowerShell(t *testing.T) {
	dir := t.TempDir()
	run := func(command string, timeout time.Duration) (string, *events.ToolOutcome) {
		return toolRunCommandWithTimeoutOutcome(context.Background(), dir, map[string]any{"command": command}, timeout)
	}
	if got, outcome := run(`Write-Output "caf`+"é"+` 雪 'q'"; (Get-Location).Path`, time.Minute); outcome.Status != events.ToolOutcomeSucceeded || !strings.Contains(got, "café 雪 'q'") {
		t.Fatalf("%s %+v", got, outcome)
	}
	if _, outcome := run(`cmd /c exit 7`, time.Minute); outcome.Status != events.ToolOutcomeFailed || outcome.ExitCode == nil || *outcome.ExitCode != 7 {
		t.Fatalf("%+v", outcome)
	}
	if _, outcome := run(`Get-Item no-such-file`, time.Minute); outcome.Status != events.ToolOutcomeFailed {
		t.Fatalf("%+v", outcome)
	}
}

func TestRunCommandTimeoutEndsChildren(t *testing.T) {
	const seconds = 43217 // identifies this test's child
	started := time.Now()
	_, outcome := toolRunCommandWithTimeoutOutcome(context.Background(), t.TempDir(),
		map[string]any{"command": "cmd /c ping -n " + strconv.Itoa(seconds) + " 127.0.0.1"}, 5*time.Second)
	if outcome.Status != events.ToolOutcomeTimedOut || time.Since(started) > 20*time.Second {
		t.Fatalf("%+v after %s", outcome, time.Since(started))
	}
	out, err := exec.Command(systemProgram(`WindowsPowerShell\v1.0\powershell.exe`), "-NoProfile", "-Command",
		"(Get-CimInstance Win32_Process -Filter \"Name='ping.exe'\").CommandLine").CombinedOutput()
	if err != nil {
		t.Fatalf("list processes: %v %s", err, out)
	}
	if strings.Contains(string(out), strconv.Itoa(seconds)) {
		t.Fatalf("child survived the timeout: %s", out)
	}
}
