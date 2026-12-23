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
)

// lender is this computer's microphone and speaker: linksound.Device.
type lender interface {
	Run(context.Context, *agentlink.Conn) error
	Close() error
}

// thisSound is the microphone and speaker of the computer the person is at,
// or files in their place for a test or a demo.
func thisSound() (lender, error) {
	cfg, err := loadConversationSettings()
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

// soundAgain is how long to wait after a connection that ended as soon as it
// was made.
const soundAgain = time.Second

// lendSound gives the conversation this computer's microphone and speaker
// until ctx ends, again after each lost connection and as soon as the window
// itself is back. It ends when another window has taken the sound, which it
// does not take back, and when the conversation is typed only or over: dial's
// *agentlink.Final. Why it ended goes to the diagnostics log: the window has
// the terminal.
func lendSound(ctx context.Context, sound lender, dial func(context.Context) (*agentlink.Conn, error)) {
	for ctx.Err() == nil {
		conn, err := agentlink.Redial(ctx, dial)
		began := time.Now()
		if err == nil {
			err = sound.Run(ctx, conn)
		}
		if ctx.Err() != nil {
			return
		}
		if !errors.Is(err, linksound.ErrGone) {
			fmt.Fprintln(os.Stderr, "obey-voice: this window's sound ended:", err)
			return
		}
		if time.Since(began) < soundAgain {
			select {
			case <-ctx.Done():
			case <-time.After(soundAgain):
			}
		}
	}
}

var connectSoundScript, connectSoundOut string
