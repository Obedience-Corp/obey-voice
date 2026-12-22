//go:build !integration

package cmd

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/linksound"
)

// lenderFake is a microphone and speaker whose connections end as listed.
type lenderFake struct {
	ends []error
	runs int
}

func (l *lenderFake) Close() error { return nil }
func (l *lenderFake) Run(ctx context.Context, _ *agentlink.Conn) error {
	l.runs++
	if l.runs > len(l.ends) {
		<-ctx.Done()
		return ctx.Err()
	}
	return l.ends[l.runs-1]
}

func TestSoundIsLentAgainOnlyAfterALostConnection(t *testing.T) {
	refused := errors.New("no sound: this conversation is typed only")
	for name, c := range map[string]struct {
		ends []error
		runs int
	}{
		"lost, then lost again": {[]error{linksound.ErrGone, linksound.ErrGone}, 3},
		// Coming back by itself would open this microphone while the person
		// is at the other window.
		"another window took it": {[]error{agentlink.ErrSeatTaken}, 1},
		"typed only":             {[]error{refused}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				sound := &lenderFake{ends: c.ends}
				done := make(chan struct{})
				go func() {
					defer close(done)
					lendSound(ctx, sound, func(context.Context) (*agentlink.Conn, error) { return nil, nil })
				}()
				if c.runs > len(c.ends) {
					// Long enough for every retry, and then it is stopped.
					time.Sleep(3 * soundRedialMax)
					cancel()
				}
				<-done
				cancel()
				if sound.runs != c.runs {
					t.Fatalf("the sound was lent %d times, want %d", sound.runs, c.runs)
				}
			})
		})
	}
}

func TestSoundEndsWithTheConversation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sound, dials := &lenderFake{}, 0
		lendSound(t.Context(), sound, func(context.Context) (*agentlink.Conn, error) {
			if dials++; dials < 3 {
				return nil, errors.New("no route to host")
			}
			return nil, &agentlink.Final{Err: errors.New("the conversation has ended")}
		})
		if dials != 3 || sound.runs != 0 {
			t.Fatalf("%d dials, lent %d times", dials, sound.runs)
		}
	})
}
