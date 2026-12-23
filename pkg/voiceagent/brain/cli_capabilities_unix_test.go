//go:build !windows

package brain

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCancellationDoesNotProveDescendantExit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pidFile := t.TempDir() + "/child.pid"
	cmd := exec.CommandContext(ctx, "sh", "-c", `sleep 30 & child=$!; echo $child > "$1"; wait`, "sh", pidFile)
	// Cleanup owns this fixture's process group even if readiness fails.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() }()
	pid := 0
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(pidFile)
		if err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			if pid > 0 {
				break
			}
		}
		time.Sleep(time.Millisecond)
	}
	if pid <= 0 {
		t.Fatal("helper did not publish child readiness")
	}
	cancel()
	if err := cmd.Wait(); err == nil {
		t.Fatal("helper survived cancellation")
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("child %d not observable after helper cancellation: %v", pid, err)
	}
}
