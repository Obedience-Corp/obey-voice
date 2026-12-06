package brain

import (
	"context"
	"sync"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/job"
)

// RequestClass is a mark a live request carries that can make its later
// model rounds count as a background job's in a model's slot gate, once the
// request is moved to a background job. It can be set after the request
// started, so it is a cell in the context rather than a value of it.
type RequestClass struct {
	mu         sync.Mutex
	background bool
	waiting    int
	onWait     func(waiting bool)
}

type requestClassKey struct{}

// WithRequestClass gives ctx a request class, live until MarkBackground.
func WithRequestClass(ctx context.Context) (context.Context, *RequestClass) {
	c := &RequestClass{}
	return context.WithValue(ctx, requestClassKey{}, c), c
}

// BackgroundRequest reports whether a request with ctx waits for live
// requests in a model's slot gate: a job's, or one moved to a job.
func BackgroundRequest(ctx context.Context) bool {
	return job.IDFromContext(ctx) != "" || requestClassFrom(ctx).isBackground()
}

func requestClassFrom(ctx context.Context) *RequestClass {
	c, _ := ctx.Value(requestClassKey{}).(*RequestClass)
	return c
}

// MarkBackground makes the request's later rounds wait for live requests as
// a job's do. A round already sent keeps the slot it holds.
func (c *RequestClass) MarkBackground() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.background = true
}

// OnSlotWait calls fn with true while a round of the request waits for a
// slot and with false once it has one. A round waiting when fn is set is
// reported at once.
func (c *RequestClass) OnSlotWait(fn func(waiting bool)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onWait = fn
	if fn != nil && c.waiting > 0 {
		fn(true)
	}
}

func (c *RequestClass) isBackground() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.background
}

func (c *RequestClass) wait(start bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	before := c.waiting > 0
	if start {
		c.waiting++
	} else {
		c.waiting--
	}
	if now := c.waiting > 0; now != before && c.onWait != nil {
		c.onWait(now)
	}
}
