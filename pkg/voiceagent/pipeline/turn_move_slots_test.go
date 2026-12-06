package pipeline

import (
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// A request is live until its turn is moved; its later rounds then wait for
// live requests in the model's slot gate as a job's do.
func TestMovedRequestCountsAsAJobRequest(t *testing.T) {
	c := newMovingConversation(t)
	c.holdTurn()
	c.anika.mu.Lock()
	held := c.anika.holdCtx
	c.anika.mu.Unlock()
	if brain.BackgroundRequest(held) {
		t.Fatal("a live request reads as a job's before it is moved")
	}
	c.move()
	if !brain.BackgroundRequest(held) {
		t.Fatal("the moved request still reads as live")
	}
	close(c.anika.release)
	c.next(func(e events.Event) bool { _, ok := e.(events.JobFinished); return ok })
}

// Time a moved request's round spends waiting for a live request to free the
// model is not silence: the idle limit counts again from when it has a slot.
func TestIdleWatchPausesWhileWaitingForASlot(t *testing.T) {
	limit := 100 * time.Millisecond
	fired := make(chan struct{})
	w := &idleWatch{limit: limit}
	w.timer = time.AfterFunc(limit, func() {
		w.mu.Lock()
		w.fired = true
		w.mu.Unlock()
		close(fired)
	})
	w.slotWait(true)
	w.touch()
	select {
	case <-fired:
		t.Fatal("the watch fired while a round waited for a slot")
	case <-time.After(3 * limit):
	}
	w.slotWait(false)
	select {
	case <-fired:
	case <-time.After(10 * limit):
		t.Fatal("the watch did not run again once the round had a slot")
	}
	if !w.stop() {
		t.Fatal("stop did not report the watch fired")
	}
}

func TestIdleWatchStoppedIgnoresSlotWaits(t *testing.T) {
	w := &idleWatch{limit: 20 * time.Millisecond}
	w.timer = time.AfterFunc(w.limit, func() {
		w.mu.Lock()
		w.fired = true
		w.mu.Unlock()
	})
	w.stop()
	w.slotWait(true)
	w.slotWait(false)
	time.Sleep(5 * w.limit)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.fired {
		t.Fatal("a slot wait after the job ended restarted its watch")
	}
}
