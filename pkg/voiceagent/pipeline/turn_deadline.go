package pipeline

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
)

// brainTimeout returns the per-turn model deadline and whether it is armed.
func (p *Pipeline) brainTimeout() (time.Duration, bool) {
	if p.BrainTurnTimeout < 0 {
		return 0, false
	}
	if p.BrainTurnTimeout > 0 {
		return p.BrainTurnTimeout, true
	}
	return defaultBrainTurnTimeout, true
}

// withBrainTimeout derives a child context that expires after idle brain work.
// Tokens and tool activity reset the timer, and it is paused while a model
// request is still reading its prompt; parent cancellation still wins
// immediately.
func (p *Pipeline) withBrainTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	d, ok := p.brainTimeout()
	if !ok {
		return context.WithCancel(ctx)
	}
	ctx, activity := brain.WithModelActivity(ctx)
	ctx, cancel := context.WithCancelCause(ctx)
	clock := newIdleClock(d, func() { cancel(context.DeadlineExceeded) })
	unwatch := activity.Watch(brain.ActivityWatch{Reading: clock.reading, Output: clock.touch})
	p.brainDeadlineMu.Lock()
	outer := p.brainDeadlineBump
	p.brainDeadlineBump = clock.touch
	p.brainDeadlineMu.Unlock()
	return ctx, func() {
		unwatch()
		p.brainDeadlineMu.Lock()
		p.brainDeadlineBump = outer
		p.brainDeadlineMu.Unlock()
		clock.stop()
		cancel(nil)
	}
}

// idleClock calls fire once limit passes with no activity. It does not run
// while a model request is reading its prompt or a round waits for a model
// slot; when both end it counts the whole limit again.
type idleClock struct {
	mu     sync.Mutex
	timer  *time.Timer
	limit  time.Duration
	due    time.Time
	isRead bool
	isWait bool
	fired  bool
	ended  bool
	// release runs once, when the clock stops.
	release func()
}

func newIdleClock(limit time.Duration, fire func()) *idleClock {
	c := &idleClock{limit: limit, due: time.Now().Add(limit)}
	c.timer = time.AfterFunc(limit, func() {
		c.mu.Lock()
		if c.ended || c.fired || c.pausedLocked() || time.Now().Before(c.due) {
			c.mu.Unlock()
			return
		}
		c.fired = true
		c.mu.Unlock()
		fire()
	})
	return c
}

func (c *idleClock) pausedLocked() bool { return c.isRead || c.isWait }

func (c *idleClock) restartLocked() {
	c.due = time.Now().Add(c.limit)
	c.timer.Stop()
	c.timer.Reset(c.limit)
}

// touch counts the limit again from now.
func (c *idleClock) touch() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fired || c.ended || c.pausedLocked() {
		return
	}
	c.restartLocked()
}

func (c *idleClock) reading(on bool) { c.pause(&c.isRead, on) }

func (c *idleClock) slotWait(on bool) { c.pause(&c.isWait, on) }

func (c *idleClock) pause(flag *bool, on bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fired || c.ended || *flag == on {
		return
	}
	*flag = on
	if c.pausedLocked() {
		c.timer.Stop()
		return
	}
	c.restartLocked()
}

// stop ends the clock and reports whether it had fired. release runs after
// the clock's lock is let go, since activity callbacks take it under the
// ModelActivity's lock.
func (c *idleClock) stop() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	release := c.release
	if c.ended {
		release = nil
	}
	c.ended = true
	c.timer.Stop()
	fired := c.fired
	c.mu.Unlock()
	if release != nil {
		release()
	}
	return fired
}

func (p *Pipeline) bumpBrainDeadline() {
	p.brainDeadlineMu.Lock()
	bump := p.brainDeadlineBump
	p.brainDeadlineMu.Unlock()
	if bump != nil {
		bump()
	}
}

// mapIdleDeadline turns an idle-timer cancel into DeadlineExceeded so callers
// that already distinguish a stall from a barge-in keep working.
func mapIdleDeadline(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, context.Canceled) && errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return err
}
