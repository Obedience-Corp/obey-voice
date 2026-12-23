package hostctl

import (
	"context"
	"os/exec"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/host"
)

func TestAwakeOnlyWhileADeviceIsConnected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var open atomic.Pointer[[]host.Conversation]
		var holding, holds atomic.Int32
		p := &Process{Conversations: func() []host.Conversation { return *open.Load() }}
		now := func(what string, want int32, conversations ...host.Conversation) {
			t.Helper()
			open.Store(&conversations)
			time.Sleep(3 * awakeEvery)
			if got := holding.Load(); got != want {
				t.Fatalf("%s: %d held, want %d", what, got, want)
			}
		}
		open.Store(&[]host.Conversation{})
		ctx, cancel := context.WithCancel(t.Context())
		go p.keepAwake(ctx, func() (func(), error) {
			holds.Add(1)
			holding.Add(1)
			return func() { holding.Add(-1) }, nil
		})
		now("waiting for devices", 0)
		now("a conversation its device has left", 0, host.Conversation{})
		now("one connected", 1, host.Conversation{}, host.Conversation{Links: 2})
		now("two connected", 1, host.Conversation{Links: 1}, host.Conversation{Links: 1})
		now("left", 0, host.Conversation{}, host.Conversation{})
		now("back", 1, host.Conversation{Links: 1})
		cancel()
		synctest.Wait()
		if holding.Load() != 0 || holds.Load() != 2 {
			t.Fatalf("after the host: %d held, %d times", holding.Load(), holds.Load())
		}
	})
}

func TestAComputerThatCannotBeKeptAwake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		tries := 0
		p := &Process{Conversations: func() []host.Conversation { return []host.Conversation{{Links: 1}} }}
		ended := make(chan struct{})
		go func() {
			p.keepAwake(ctx, func() (func(), error) {
				tries++
				return holdUntilReleased([]string{"obey-voice-no-such-program"})
			})
			close(ended)
		}()
		time.Sleep(time.Minute)
		cancel()
		<-ended
		if tries != 1 {
			t.Fatalf("tried %d times", tries)
		}
	})
}

func TestReleasingEndsTheChild(t *testing.T) {
	cat, err := exec.LookPath("cat")
	if err != nil {
		t.Skip(err)
	}
	release, err := holdUntilReleased([]string{cat})
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	release()
	if took := time.Since(began); took >= time.Second {
		t.Fatalf("it had to be killed, after %v", took)
	}
}
