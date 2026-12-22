//go:build !integration

package cmd

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/linksound"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// lender is this computer's microphone and speaker: linksound.Device.
type lender interface {
	Run(context.Context, *agentlink.Conn) error
	Close() error
}

// thisSound is the microphone and speaker of the computer the person is at,
// or files in their place for a test or a demo.
func thisSound() (lender, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	// Each window is a device of its own: two on one computer contend for a
	// conversation's sound as two computers would.
	name := rand.Text()
	if connectSoundScript != "" {
		return linksound.NewScripted(cfg, name, connectSoundScript, connectSoundOut)
	}
	return linksound.NewDevice(cfg, name)
}

// useThisSound lends the conversation dial reaches this computer's microphone
// and speaker until stop.
func useThisSound(ctx context.Context, dial func(context.Context) (*agentlink.Conn, error)) (stop func(), err error) {
	sound, err := thisSound()
	if err != nil {
		return nil, err
	}
	// The window is about to own the terminal.
	restore, err := appTUI.DiagnosticsToLog()
	if err != nil {
		return nil, errors.Join(err, sound.Close())
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		lendSound(ctx, sound, dial)
	}()
	return func() {
		cancel()
		<-done
		_ = sound.Close()
		_ = restore()
	}, nil
}

const (
	soundRedialFirst = 250 * time.Millisecond
	soundRedialMax   = 5 * time.Second
	// soundHeld is how long a connection has to last for the next to be
	// tried at once.
	soundHeld = 10 * time.Second
)

// lendSound gives the conversation this computer's microphone and speaker
// until ctx ends, again after each lost connection. It ends when another
// window has taken the sound, which it does not take back, and when the
// conversation is typed only or over. dial's *agentlink.Final is an error
// that trying again will not change. Why it ended goes to the diagnostics
// log: the window has the terminal.
func lendSound(ctx context.Context, sound lender, dial func(context.Context) (*agentlink.Conn, error)) {
	wait := soundRedialFirst
	for ctx.Err() == nil {
		began := time.Now()
		conn, err := dial(ctx)
		if err == nil {
			err = sound.Run(ctx, conn)
			if !errors.Is(err, linksound.ErrGone) {
				if ctx.Err() == nil {
					fmt.Fprintln(os.Stderr, "obey-voice: this window's sound ended:", err)
				}
				return
			}
		} else if _, final := errors.AsType[*agentlink.Final](err); final {
			fmt.Fprintln(os.Stderr, "obey-voice: this window's sound ended:", err)
			return
		}
		if time.Since(began) > soundHeld {
			wait = soundRedialFirst
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, soundRedialMax)
	}
}

var connectSoundScript, connectSoundOut string
