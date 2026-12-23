// Package window puts a conversation on another computer in this terminal, and
// lends it this computer's microphone and speaker.
package window

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/connect"
	"github.com/Obedience-Corp/obey-voice/internal/linksound"
	"github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// Dial is agentlink's way to a conversation: for a window, for its sound, and
// for anything else that speaks to it. A reason to stop trying is an
// *agentlink.Final, and every reason the computer gave is a *connect.Error.
func Dial(to *connect.Conversation) func(context.Context) (*agentlink.Conn, error) {
	return func(ctx context.Context) (*agentlink.Conn, error) {
		link, err := to.Link(ctx)
		var conn *agentlink.Conn
		if err == nil {
			if conn, err = agentlink.Open(ctx, link); err == nil {
				return conn, nil
			}
		}
		if _, other := errors.AsType[*agentlink.MismatchError](err); other {
			err = &connect.Error{Kind: connect.Version, Computer: to.Computer.Name,
				Message: fmt.Sprintf("%s and this device have versions of Obey Voice that do not work together. Update the older one", to.Computer.Name)}
		}
		if why, ok := errors.AsType[*connect.Error](err); ok && why.Final() {
			return nil, &agentlink.Final{Err: why}
		}
		return nil, err
	}
}

// Sound is a microphone and a speaker to lend: *linksound.Device.
type Sound interface {
	Run(context.Context, *agentlink.Conn) error
	Close() error
}

// NewSound is this computer's microphone and speaker, as its own settings have
// them. Nothing is opened yet. script and out put files in their place, for a
// test or a demo: see linksound.Scripted.
func NewSound(cfg *config.Config, script, out string) (Sound, error) {
	// Each window is a device of its own: two on one computer contend for a
	// conversation's sound as two computers would.
	name := rand.Text()
	if script != "" {
		return linksound.NewScripted(cfg, name, script, out)
	}
	return linksound.NewDevice(cfg, name)
}

// soundAgain is how long to wait after a connection that ended as soon as it
// was made.
const soundAgain = time.Second

// LendSound gives the conversation this computer's microphone and speaker
// until ctx ends, again after each lost connection and as soon as the window
// itself is back. The error is why it ended before that: another window has
// taken the sound (agentlink.ErrSeatTaken), which it does not take back, or
// the conversation is typed only or over.
func LendSound(ctx context.Context, sound Sound, dial func(context.Context) (*agentlink.Conn, error)) error {
	for {
		conn, err := agentlink.Redial(ctx, dial)
		began := time.Now()
		if err == nil {
			err = sound.Run(ctx, conn)
		}
		if ctx.Err() != nil {
			return nil
		}
		if !errors.Is(err, linksound.ErrGone) {
			return err
		}
		if time.Since(began) < soundAgain {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(soundAgain):
			}
		}
	}
}

// Run is the window in this terminal until it is closed or the conversation
// ends. sound is lent for that long and closed after it, or nil for typing
// only.
func Run(ctx context.Context, to *connect.Conversation, sound Sound, options ...tea.ProgramOption) (closed agentlink.Closed, err error) {
	dial := Dial(to)
	if sound != nil {
		// The window is about to own the terminal.
		restore, err := tui.DiagnosticsToLog()
		if err != nil {
			return closed, errors.Join(err, sound.Close())
		}
		lending, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := LendSound(lending, sound, dial); err != nil {
				fmt.Fprintln(os.Stderr, "obey-voice: this window's sound ended:", err)
			}
		}()
		defer func() {
			cancel()
			<-done
			_ = sound.Close()
			_ = restore()
		}()
	}
	return agentlink.Window{Elsewhere: to.Computer.Name, Dial: dial}.Run(ctx, options...)
}
