package main

import (
	"context"
	"errors"
	"sync"
)

// jobs are requests that wait for a network, a person or another program. They
// run beside the request loop, which goes on answering, and the app can cancel
// each by its request ID.
type jobs struct {
	mu      sync.Mutex
	running map[uint64]context.CancelFunc
	wg      sync.WaitGroup
}

var errCancelled = errors.New("Cancelled")

func (j *jobs) run(ctx context.Context, o *output, r request, do func(context.Context) (any, error)) {
	j.start(ctx, r.ID, func(ctx context.Context) {
		result, err := do(ctx)
		if err != nil && ctx.Err() != nil {
			err = errCancelled
		}
		o.reply(r, result, err)
	})
}

// start is run for a job that answers by itself.
func (j *jobs) start(ctx context.Context, id uint64, do func(context.Context)) {
	ctx, cancel := context.WithCancel(ctx)
	j.mu.Lock()
	if j.running == nil {
		j.running = make(map[uint64]context.CancelFunc)
	}
	j.running[id] = cancel
	j.mu.Unlock()
	j.wg.Go(func() {
		defer cancel()
		defer func() {
			j.mu.Lock()
			delete(j.running, id)
			j.mu.Unlock()
		}()
		do(ctx)
	})
}

// cancel ends a job, which then answers its request. One that has answered
// already is left alone.
func (j *jobs) cancel(id uint64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if cancel := j.running[id]; cancel != nil {
		cancel()
	}
}

// watch is something that is looked at for as long as a screen shows it. The
// request loop never waits for one to end: the next begins when it has.
type watch struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (w *watch) start(ctx context.Context, look func(context.Context)) {
	w.stop()
	before, done := w.done, make(chan struct{})
	ctx, w.cancel = context.WithCancel(ctx)
	w.done = done
	go func() {
		defer close(done)
		if before != nil {
			<-before
		}
		look(ctx)
	}()
}

func (w *watch) stop() {
	if w.cancel != nil {
		w.cancel()
	}
}

// wait returns when it has ended, after stop.
func (w *watch) wait() {
	if w.done != nil {
		<-w.done
	}
}
