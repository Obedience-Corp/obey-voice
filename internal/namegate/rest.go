package namegate

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/summon"
)

const (
	// DefaultCheck is how long the recogniser listens after the keyword
	// listener heard a name, for speech to start. A request said in one
	// breath with the name is already under way; the name said alone is
	// recognised from the audio kept. What this bounds is a false match with
	// nothing after it.
	DefaultCheck = 6 * time.Second
	// DefaultPreRoll is how much audio from before the keyword hit the
	// recogniser is given. The hit is reported some tenths of a second after
	// the name ends, and the name itself has to be in the transcript for the
	// gate to pass it.
	DefaultPreRoll = 2500 * time.Millisecond

	// staleHit is how old a keyword hit may be and still wake the loop. One
	// heard while a turn was still running is not about what is said now.
	staleHit = 3 * time.Second
	// hearingGrace is how often the end of listening is put off while
	// someone is still mid-sentence.
	hearingGrace = 500 * time.Millisecond
)

// Rest keeps a voice loop from recognising speech while the assistant is
// asleep. It is the app.Rester of an assistant left running: asleep, only a
// keyword listener hears the microphone. When that hears a name, the loop
// recognises one utterance, starting from just before the name, and the gate
// decides as it always does whether it was for the assistant. The keyword
// listener never decides that; a word that sounds like the name costs one
// recognised utterance and gets no reply. Once the gate lets something
// through, the loop runs ordinary turns until the gate's windows close.
type Rest struct {
	// Gate is the name summon gate the loop's turns go through.
	Gate *summon.Gate
	// ListenFrom makes the next turn start from that much earlier audio:
	// pipeline.Pipeline.ListenFrom.
	ListenFrom func(back time.Duration) bool
	// Check and PreRoll default to DefaultCheck and DefaultPreRoll.
	Check, PreRoll time.Duration
	// Note, if set, is told when the loop falls asleep and when it starts
	// listening because it heard a name.
	Note func(string)
	// Asleep, if set, is told each time the loop falls asleep (true) and
	// each time it starts recognising again (false).
	Asleep func(bool)

	once    sync.Once
	heard   chan time.Time
	hearing atomic.Bool
	engaged atomic.Bool
	off     atomic.Bool
	asleep  bool
}

func (r *Rest) init() {
	r.once.Do(func() {
		r.heard = make(chan time.Time, 1)
		if r.Check <= 0 {
			r.Check = DefaultCheck
		}
		if r.PreRoll <= 0 {
			r.PreRoll = DefaultPreRoll
		}
	})
}

// Follow has r learn from the conversation's events: a name heard by the
// keyword listener, speech in progress, a reply under way. The returned
// function stops it.
func (r *Rest) Follow(bus *events.Bus) (stop func()) {
	r.init()
	return bus.SubscribeAll(func(e events.Event) {
		switch e := e.(type) {
		case events.NameHeard:
			r.Heard(e.At)
		case events.STTPhase:
			r.hearing.Store(e.Phase == "hearing" || e.Phase == "transcribing")
		case events.ThinkingStarted:
			r.engaged.Store(true)
		}
	})
}

// Heard records that the keyword listener heard a name at at.
func (r *Rest) Heard(at time.Time) {
	r.init()
	select {
	case <-r.heard: // keep only the newest
	default:
	}
	select {
	case r.heard <- at:
	default:
	}
}

// Disable makes the loop recognise everything again, as a loop with no Rest
// does. It is for a keyword listener that has stopped hearing: asleep with
// nothing listening for the name would be deaf.
func (r *Rest) Disable() {
	r.init()
	r.off.Store(true)
	r.Heard(time.Now())
}

func (r *Rest) tell(asleep bool) {
	if r.Asleep != nil {
		r.Asleep(asleep)
	}
}

func (r *Rest) note(text string) {
	if r.Note != nil {
		r.Note(text)
	}
}

// Rest implements app.Rester.
func (r *Rest) Rest(ctx context.Context, idle func()) (listen context.Context, lapsed func() bool, ok bool) {
	r.init()
	never := func() bool { return false }
	if idle != nil {
		idle()
	}
	if r.off.Load() {
		return ctx, never, ctx.Err() == nil
	}
	until := r.Gate.AwakeUntil()
	if until.IsZero() {
		if !r.asleep {
			r.asleep = true
			r.note("Asleep. Listening only for the name.")
			r.tell(true)
		}
		if !r.sleep(ctx, idle) {
			return nil, nil, false
		}
		if r.off.Load() {
			r.asleep = false
			r.tell(false)
			return ctx, never, true
		}
		if until = r.Gate.AwakeUntil(); until.IsZero() {
			// Heard the name: one utterance, from before the name was said.
			if r.ListenFrom != nil {
				r.ListenFrom(r.PreRoll)
			}
			until = time.Now().Add(r.Check)
			r.note("Heard the name. Listening.")
		}
	}
	if r.asleep {
		r.tell(false)
	}
	r.asleep = false
	r.engaged.Store(false)

	listen, cancel := context.WithCancel(ctx)
	var gaveUp atomic.Bool
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			timer := time.NewTimer(time.Until(until))
			select {
			case <-listen.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			if r.engaged.Load() {
				return // a reply is under way; the turn ends itself
			}
			if later := r.Gate.AwakeUntil(); later.After(until) {
				until = later
				continue
			}
			if r.hearing.Load() {
				until = time.Now().Add(hearingGrace)
				continue
			}
			gaveUp.Store(true)
			cancel()
			return
		}
	}()
	return listen, func() bool {
		cancel()
		<-finished
		return gaveUp.Load()
	}, true
}

// sleep waits for the keyword listener to hear a name, or for the gate to be
// woken some other way. False means ctx ended.
func (r *Rest) sleep(ctx context.Context, idle func()) bool {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case at := <-r.heard:
			if r.off.Load() || time.Since(at) <= staleHit {
				return true
			}
		case <-ticker.C:
			if idle != nil {
				idle()
			}
			// A result spoken while asleep opens the follow-up window.
			if !r.Gate.AwakeUntil().IsZero() {
				return true
			}
		}
	}
}
