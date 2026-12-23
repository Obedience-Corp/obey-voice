//go:build unix

package agentlink

import (
	"os/signal"
	"syscall"
	"testing"
)

// What opened the window can end it for the same signal, at the same moment.
func TestASignalEndsAWindow(t *testing.T) {
	for range 30 {
		_, chat := serving(t)
		ctx, stop := signal.NotifyContext(t.Context(), syscall.SIGTERM)
		_, _, done := windowedIn(t, ctx, chat, &network{})
		if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if r := ended(t, done); r.err != nil || r.closed.How != Left {
			t.Fatalf("closed %+v, %v", r.closed, r.err)
		}
		stop()
	}
}
