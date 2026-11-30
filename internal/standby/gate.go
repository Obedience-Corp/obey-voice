// Package standby lets one conversation stand aside while another has the
// user's attention. A product's assistant can run with no window open and
// answer to its name; when the user opens the chat, that background
// conversation stops listening and releases the microphone until the chat
// closes.
//
// The chat does not send "pause" and "resume". It holds a connection open for
// as long as it runs, and the background conversation is paused while anyone
// holds one. A chat that crashes or is killed lets go like any other, because
// the operating system closes its connection.
package standby

import (
	"context"
	"sync"
)

// Gate is the paused state of one conversation loop. The loop asks it for a
// context per turn and waits on it between turns; whoever wants the loop out
// of the way calls Hold and later Release.
type Gate struct {
	mu      sync.Mutex
	holders int
	parked  bool
	turn    *turn
	// changed is closed and replaced on every state change, so any number of
	// waiters can sleep on it with a context.
	changed chan struct{}
}

type turn struct {
	cancel      context.CancelFunc
	interrupted bool
}

// NewGate returns a gate nobody holds.
func NewGate() *Gate {
	return &Gate{changed: make(chan struct{})}
}

func (g *Gate) broadcast() {
	close(g.changed)
	g.changed = make(chan struct{})
}

// Hold asks the loop to stand aside. It stops the turn in flight and returns
// once the loop is parked, which is when the microphone has been released, or
// when ctx ends. The hold stands either way until Release.
func (g *Gate) Hold(ctx context.Context) (parked bool) {
	g.mu.Lock()
	g.holders++
	if g.turn != nil {
		g.turn.interrupted = true
		g.turn.cancel()
	}
	for !g.parked {
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
		g.mu.Lock()
	}
	g.mu.Unlock()
	return true
}

// Release ends one Hold. The loop resumes when the last one is released.
func (g *Gate) Release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.holders == 0 {
		return
	}
	g.holders--
	if g.holders == 0 {
		g.broadcast()
	}
}

// Held reports whether anyone is holding the loop aside.
func (g *Gate) Held() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.holders > 0
}

// Turn returns the context for one turn of the loop. It ends when a hold
// begins. done reports whether that is what ended it, so the loop can tell
// being asked to stand aside from being shut down.
func (g *Gate) Turn(ctx context.Context) (turnCtx context.Context, done func() (interrupted bool)) {
	turnCtx, cancel := context.WithCancel(ctx)
	t := &turn{cancel: cancel}
	g.mu.Lock()
	g.turn = t
	if g.holders > 0 {
		t.interrupted = true
		cancel()
	}
	g.mu.Unlock()
	return turnCtx, func() bool {
		cancel()
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.turn == t {
			g.turn = nil
		}
		return t.interrupted
	}
}

// Park is called by the loop between turns. With nobody holding, it returns
// at once. Otherwise it runs pause, reports the loop parked, waits for the
// last hold to be released and runs resume. It returns false when ctx ended
// first, in which case resume is not run.
func (g *Gate) Park(ctx context.Context, pause, resume func()) bool {
	if !g.Held() {
		return ctx.Err() == nil
	}
	if pause != nil {
		pause()
	}
	g.mu.Lock()
	g.parked = true
	g.broadcast()
	for g.holders > 0 {
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
		g.mu.Lock()
	}
	g.parked = false
	g.mu.Unlock()
	if resume != nil {
		resume()
	}
	return true
}
