package pipeline

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestHoldWhileWritingReleasesAtPausesAndAtTheEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		in := make(chan string)
		out := holdWhileWriting(t.Context(), in, chatModelPause)
		go func() {
			for _, s := range []string{"Let me ", "check. "} {
				in <- s
				time.Sleep(chatModelPause / 2)
			}
			time.Sleep(5 * time.Second) // a tool runs
			in <- "It is "
			in <- "raining."
			close(in)
		}()
		start := time.Now()
		if got := <-out; got != "Let me check. " {
			t.Fatalf("at the pause: %q", got)
		}
		if waited := time.Since(start); waited != chatModelPause*3/2 {
			t.Errorf("released after %v, want one pause after the last token", waited)
		}
		if got := <-out; got != "It is raining." {
			t.Fatalf("at the end: %q", got)
		}
		if _, ok := <-out; ok {
			t.Error("output still open after the reply ended")
		}
	})
}

func TestHoldWhileWritingStopsWhenInterrupted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		in := make(chan string, 1)
		in <- "never spoken"
		out := holdWhileWriting(ctx, in, time.Hour)
		synctest.Wait()
		cancel()
		if got, ok := <-out; ok {
			t.Errorf("spoke %q after the interruption", got)
		}
	})
}
