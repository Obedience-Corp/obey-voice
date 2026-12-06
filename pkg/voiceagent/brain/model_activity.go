package brain

import (
	"context"
	"sync"
)

// ModelActivity tells a caller's idle timer what the model requests sent
// under one context are doing. Ollama sends nothing back until it has read
// the whole prompt, and a long prompt with a cold cache can take minutes on
// local hardware, so silence before a request's first output is the model
// working, not a stall. It is a cell in the context, so a request moved to a
// background job keeps reporting to whoever watches it after the move.
type ModelActivity struct {
	mu      sync.Mutex
	reading int
	next    int
	watches map[int]ActivityWatch
}

// ActivityWatch hears about the requests sent under one context. Reading is
// called with true when a request is sent while none is reading, and with
// false once every request sent has returned output or ended. Output is
// called for each response a request returns.
type ActivityWatch struct {
	Reading func(reading bool)
	Output  func()
}

type modelActivityKey struct{}

// WithModelActivity gives ctx a ModelActivity, or returns the one it already
// carries so nested callers watch the same requests.
func WithModelActivity(ctx context.Context) (context.Context, *ModelActivity) {
	if a := modelActivityFrom(ctx); a != nil {
		return ctx, a
	}
	a := &ModelActivity{watches: map[int]ActivityWatch{}}
	return context.WithValue(ctx, modelActivityKey{}, a), a
}

func modelActivityFrom(ctx context.Context) *ModelActivity {
	a, _ := ctx.Value(modelActivityKey{}).(*ModelActivity)
	return a
}

// Watch adds w and returns the func that removes it. A request reading when
// w is added is reported to it at once.
func (a *ModelActivity) Watch(w ActivityWatch) (stop func()) {
	if a == nil {
		return func() {}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	id := a.next
	a.next++
	a.watches[id] = w
	if a.reading > 0 && w.Reading != nil {
		w.Reading(true)
	}
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.watches, id)
	}
}

// sent marks one request as reading its prompt. The returned value is used
// by that request's own goroutine only.
func (a *ModelActivity) sent() *requestActivity {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reading++
	if a.reading == 1 {
		a.notifyReadingLocked(true)
	}
	return &requestActivity{a: a}
}

func (a *ModelActivity) notifyReadingLocked(reading bool) {
	for _, w := range a.watches {
		if w.Reading != nil {
			w.Reading(reading)
		}
	}
}

type requestActivity struct {
	a        *ModelActivity
	answered bool
}

func (r *requestActivity) output() {
	if r == nil {
		return
	}
	r.a.mu.Lock()
	defer r.a.mu.Unlock()
	r.answeredLocked()
	for _, w := range r.a.watches {
		if w.Output != nil {
			w.Output()
		}
	}
}

func (r *requestActivity) end() {
	if r == nil {
		return
	}
	r.a.mu.Lock()
	defer r.a.mu.Unlock()
	r.answeredLocked()
}

func (r *requestActivity) answeredLocked() {
	if r.answered {
		return
	}
	r.answered = true
	r.a.reading--
	if r.a.reading == 0 {
		r.a.notifyReadingLocked(false)
	}
}
