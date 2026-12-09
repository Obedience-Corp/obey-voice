package brain

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-go-sdk/pkg/obey"
)

// RemoteTimer is a timer another brain keeps, such as one the obey daemon's
// timer tool set, as voice shows it.
type RemoteTimer struct {
	ID, Label string
	DueAt     time.Time
	// Length is the countdown it was set with; zero for a clock time.
	Length    time.Duration
	HasPrompt bool
}

// RemoteTimerFired is a reminder another brain's timer raised.
type RemoteTimerFired struct {
	ID, Label string
	DueAt     time.Time
	Late      time.Duration
	// Prompt is the timer's request, for voice to run as its own turn; empty
	// for a reminder. Persona is the persona whose brain set it.
	Prompt, Persona string
}

// TimerSink takes what a brain's own timers do outside any turn: a reminder
// coming due, and the pending list changing. The pipeline implements it.
type TimerSink interface {
	RemoteTimerFired(RemoteTimerFired)
	RemoteTimersChanged([]RemoteTimer)
}

// TimerSource is a brain that keeps timers of its own. While a sink is bound
// it keeps a session open for them to fire into and reports to the sink.
type TimerSource interface {
	BindTimers(TimerSink)
	RemoteTimers() []RemoteTimer
	CancelRemoteTimer(ctx context.Context, id string) (*RemoteTimer, error)
}

// obeyTimerConversation is a daemon session that keeps the timers its model
// sets for the session's timer owner.
type obeyTimerConversation interface {
	timersSupported() bool
	// watch follows the session's events from sequence from, backfill
	// included, until ctx ends or the stream does.
	watch(ctx context.Context, from uint64, event func(obey.Event)) error
	listTimers(ctx context.Context) ([]obey.Timer, error)
	cancelTimer(ctx context.Context, id string) (*obey.Timer, error)
}

func (c *obeySDKConversation) timersSupported() bool { return c.timers }

func (c *obeySDKConversation) watch(ctx context.Context, from uint64, event func(obey.Event)) error {
	stream, err := c.session.Attach(ctx, obey.AttachOptions{FromSequence: from})
	if err != nil {
		return err
	}
	defer stream.Close()
	for stream.Next() {
		event(stream.Event())
	}
	return stream.Err()
}

func (c *obeySDKConversation) listTimers(ctx context.Context) ([]obey.Timer, error) {
	return c.session.Timers(ctx)
}

func (c *obeySDKConversation) cancelTimer(ctx context.Context, id string) (*obey.Timer, error) {
	return c.session.CancelTimer(ctx, id)
}

// obeyTimerOwner is the owner the conversation's daemon sessions share their
// timers under: one per persona, as voice's own timers are, so they outlive
// the session after a clear, a barge-in or compaction.
func obeyTimerOwner(persona string) string {
	persona = strings.TrimSpace(persona)
	if persona == "" {
		persona = "default"
	}
	return "obey-voice:" + persona
}

// obeyTimerRequestTimeout bounds listing and cancelling timers.
const obeyTimerRequestTimeout = 15 * time.Second

// obeyWatchRetry is how long the watcher waits before attaching again after
// its stream ended on its own.
const obeyWatchRetry = 2 * time.Second

// BindTimers starts reporting the daemon's timers to sink, nil to stop. While
// bound the brain keeps a daemon session open, so a reminder that comes due
// between turns fires into it and is announced.
func (b *ObeyBrain) BindTimers(sink TimerSink) {
	b.mu.Lock()
	b.timerSink = sink
	live := b.live
	b.mu.Unlock()
	if sink == nil {
		return
	}
	if live != nil {
		b.startWatch(live)
		return
	}
	go b.ensureSession()
}

// RemoteTimers is the daemon's pending timers as last listed.
func (b *ObeyBrain) RemoteTimers() []RemoteTimer {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]RemoteTimer(nil), b.remoteTimers...)
}

// CancelRemoteTimer cancels the daemon timer numbered id.
func (b *ObeyBrain) CancelRemoteTimer(ctx context.Context, id string) (*RemoteTimer, error) {
	b.mu.Lock()
	live := b.live
	b.mu.Unlock()
	conv, ok := timerConversation(live)
	if !ok {
		return nil, fmt.Errorf("obey timers are not available right now")
	}
	ctx, cancel := context.WithTimeout(ctx, obeyTimerRequestTimeout)
	defer cancel()
	cancelled, err := conv.cancelTimer(ctx, id)
	if err != nil {
		return nil, err
	}
	b.refreshTimers(live)
	out := remoteTimer(*cancelled)
	return &out, nil
}

// ensureSession opens the conversation's daemon session ahead of the next
// turn when timers are bound and none is open, so the daemon has somewhere to
// deliver a due timer. It waits for a running turn, which opens its own.
func (b *ObeyBrain) ensureSession() {
	b.turnMu.Lock()
	defer b.turnMu.Unlock()
	b.mu.Lock()
	ready := b.timerSink != nil && !b.closed && b.live == nil && b.sessions != nil && b.timerOwner != ""
	b.mu.Unlock()
	if !ready {
		return
	}
	options, err := b.runOptions(b.lastTools())
	if err != nil || strings.TrimSpace(options.Camp) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), obeySessionStopTimeout)
	defer cancel()
	sessionOpts := options.SessionOptions
	sessionOpts.TimerOwner = b.timerOwner
	conv, err := b.sessions.open(ctx, sessionOpts)
	if err != nil {
		slog.Warn("obey: could not open a session for timers", "error", err)
		return
	}
	live := &obeyLive{conv: conv, key: obeySessionKey(options.SessionOptions, b.systemPrompt), unseeded: true}
	b.mu.Lock()
	if b.closed || b.live != nil {
		b.mu.Unlock()
		stopCtx, stop := context.WithTimeout(context.Background(), obeySessionStopTimeout)
		_ = conv.stop(stopCtx)
		stop()
		return
	}
	b.live = live
	b.mu.Unlock()
	b.startWatch(live)
}

// lastTools is whether the last conversation turn had tools, so a session
// opened ahead of the next turn matches it; true before any turn.
func (b *ObeyBrain) lastTools() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.toolsOff
}

func timerConversation(live *obeyLive) (obeyTimerConversation, bool) {
	if live == nil {
		return nil, false
	}
	conv, ok := live.conv.(obeyTimerConversation)
	if !ok || !conv.timersSupported() {
		return nil, false
	}
	return conv, true
}

// startWatch follows live's events for reminders while a sink is bound. It
// runs until the session is dropped.
func (b *ObeyBrain) startWatch(live *obeyLive) {
	conv, ok := timerConversation(live)
	if !ok {
		return
	}
	b.mu.Lock()
	if b.timerSink == nil || live.stopWatch != nil || b.live != live {
		b.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	live.stopWatch = cancel
	b.mu.Unlock()
	go b.watchTimers(ctx, live, conv)
}

func (b *ObeyBrain) watchTimers(ctx context.Context, live *obeyLive, conv obeyTimerConversation) {
	b.refreshTimers(live)
	var seen uint64
	timerCall := false
	for ctx.Err() == nil {
		err := conv.watch(ctx, seen, func(ev obey.Event) {
			if ev.DurableSequence != nil {
				if *ev.DurableSequence <= seen {
					return
				}
				seen = *ev.DurableSequence
			}
			switch {
			case ev.Kind == obey.EventTimerFired && ev.TimerFired != nil:
				b.timerFired(live, RemoteTimerFired{ID: ev.TimerFired.TimerID, Label: ev.TimerFired.Label, DueAt: ev.TimerFired.DueAt, Late: ev.TimerFired.Late, Prompt: ev.TimerFired.Prompt})
			case ev.Kind == obey.EventBackfill && ev.Backfill != nil:
				if ev.Backfill.Sequence > seen {
					seen = ev.Backfill.Sequence
				}
				if fired, ok := backfilledTimerFired(ev.Backfill); ok {
					b.timerFired(live, fired)
				}
			case ev.Kind == obey.EventToolCall && ev.ToolCall != nil:
				timerCall = ev.ToolCall.Name == "timer"
			case ev.Kind == obey.EventToolResult && timerCall:
				timerCall = false
				b.refreshTimers(live)
			}
		})
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Warn("obey: timer watch ended", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(obeyWatchRetry):
		}
	}
}

// backfilledTimerFired reads a reminder from a transcript row the watcher
// missed live: one that fired between the session's creation and the attach.
func backfilledTimerFired(entry *obey.TranscriptEntry) (RemoteTimerFired, bool) {
	if entry.ActivityType != "AGENT_TIMER_FIRED" && entry.Kind != "timer_fired" {
		return RemoteTimerFired{}, false
	}
	var meta struct {
		ID     string `json:"timer_id"`
		Label  string `json:"label"`
		DueAt  string `json:"due_at"`
		LateMS string `json:"late_ms"`
		Prompt string `json:"prompt"`
	}
	if json.Unmarshal(entry.Metadata, &meta) != nil || meta.ID == "" {
		return RemoteTimerFired{}, false
	}
	fired := RemoteTimerFired{ID: meta.ID, Label: meta.Label, Prompt: meta.Prompt}
	if due, err := time.Parse(time.RFC3339, meta.DueAt); err == nil {
		fired.DueAt = due
	}
	if ms, err := strconv.ParseInt(meta.LateMS, 10, 64); err == nil {
		fired.Late = time.Duration(ms) * time.Millisecond
	}
	return fired, true
}

// timerFired hands a reminder to the sink while live is the session in use,
// then refreshes the pending list.
func (b *ObeyBrain) timerFired(live *obeyLive, fired RemoteTimerFired) {
	b.mu.Lock()
	sink := b.timerSink
	current := b.live == live
	b.mu.Unlock()
	if sink == nil || !current {
		return
	}
	if b.cfg != nil {
		fired.Persona = b.cfg.ActivePersona
	}
	sink.RemoteTimerFired(fired)
	b.refreshTimers(live)
}

// refreshTimers lists live's timers and reports them to the sink.
func (b *ObeyBrain) refreshTimers(live *obeyLive) {
	conv, ok := timerConversation(live)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), obeyTimerRequestTimeout)
	defer cancel()
	list, err := conv.listTimers(ctx)
	if err != nil {
		slog.Warn("obey: could not list timers", "error", err)
		return
	}
	out := make([]RemoteTimer, len(list))
	for i, t := range list {
		out[i] = remoteTimer(t)
	}
	b.mu.Lock()
	if b.live != live {
		b.mu.Unlock()
		return
	}
	b.remoteTimers = out
	sink := b.timerSink
	b.mu.Unlock()
	if sink != nil {
		sink.RemoteTimersChanged(append([]RemoteTimer(nil), out...))
	}
}

func remoteTimer(t obey.Timer) RemoteTimer {
	return RemoteTimer{ID: t.TimerID, Label: t.Label, DueAt: t.DueAt, Length: t.Length, HasPrompt: t.HasPrompt}
}
