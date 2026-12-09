package pipeline

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/timers"
)

// remoteTimerPrefix marks a timer the brain keeps, such as one the Obey
// daemon's timer tool set, apart from voice's own, whose ids are numbers too.
const remoteTimerPrefix = "obey:"

// remoteTimerState is the brain's timers as voice shows them.
type remoteTimerState struct {
	mu     sync.Mutex
	source brain.TimerSource
	list   []brain.RemoteTimer
}

// bindRemoteTimers reports the current brain's own timers into voice's timer
// system, and stops reporting a replaced brain's. Called when the brain is
// set or replaced.
func (p *Pipeline) bindRemoteTimers() {
	if p == nil {
		return
	}
	source, _ := p.Brain.(brain.TimerSource)
	p.remoteTimers.mu.Lock()
	old := p.remoteTimers.source
	p.remoteTimers.source = source
	if old != source {
		p.remoteTimers.list = nil
	}
	p.remoteTimers.mu.Unlock()
	if old == source {
		return
	}
	if old != nil {
		old.BindTimers(nil)
	}
	if source != nil {
		source.BindTimers(remoteTimerSink{p: p, source: source})
	}
	p.emitTimers()
}

// remoteTimerSink takes one brain's timers; a replaced brain's are ignored.
type remoteTimerSink struct {
	p      *Pipeline
	source brain.TimerSource
}

func (s remoteTimerSink) current() bool {
	s.p.remoteTimers.mu.Lock()
	defer s.p.remoteTimers.mu.Unlock()
	return s.p.remoteTimers.source == s.source
}

// RemoteTimersChanged shows the brain's pending timers in the panel.
func (s remoteTimerSink) RemoteTimersChanged(list []brain.RemoteTimer) {
	s.p.remoteTimers.mu.Lock()
	if s.p.remoteTimers.source != s.source {
		s.p.remoteTimers.mu.Unlock()
		return
	}
	s.p.remoteTimers.list = list
	s.p.remoteTimers.mu.Unlock()
	s.p.emitTimers()
}

// RemoteTimerFired handles a brain's timer coming due the way voice handles
// its own: a reminder is shown at once, then chimed and spoken at the next
// pause; a timer with a prompt is shown and its prompt runs as a turn then.
func (s remoteTimerSink) RemoteTimerFired(fired brain.RemoteTimerFired) {
	if !s.current() {
		return
	}
	t := timers.Timer{ID: remoteTimerPrefix + fired.ID, Label: fired.Label, DueAt: fired.DueAt, Prompt: fired.Prompt, Persona: fired.Persona}
	// The pending list still has the timer: it says whether it was a
	// countdown ("Timer: tea.") or a reminder for a time.
	for _, r := range s.p.remoteTimerList() {
		if r.ID == fired.ID {
			t.Length = r.Length
		}
	}
	s.p.timerFired(timers.Fired{Timer: t, Late: fired.Late})
}

// remoteTimerList is the brain's pending timers as last reported.
func (p *Pipeline) remoteTimerList() []brain.RemoteTimer {
	p.remoteTimers.mu.Lock()
	defer p.remoteTimers.mu.Unlock()
	return append([]brain.RemoteTimer(nil), p.remoteTimers.list...)
}

func (p *Pipeline) remoteTimerSource() brain.TimerSource {
	p.remoteTimers.mu.Lock()
	defer p.remoteTimers.mu.Unlock()
	return p.remoteTimers.source
}

// remoteTimerViews is the brain's pending timers for the panel, with ids that
// cannot be taken for voice's own.
func (p *Pipeline) remoteTimerViews() []events.TimerView {
	list := p.remoteTimerList()
	views := make([]events.TimerView, len(list))
	for i, t := range list {
		views[i] = events.TimerView{ID: remoteTimerPrefix + t.ID, Label: t.Label, DueAt: t.DueAt, Length: t.Length}
	}
	return views
}

// cancelRemoteTimer cancels the brain's timer ref names: "obey:<n>", or a
// label that matches exactly one of the brain's timers. matches lists the
// brain's timers ref could mean when it names none or several.
func (p *Pipeline) cancelRemoteTimer(ref string) (cancelled *timers.Timer, matches []timers.Timer, err error) {
	source := p.remoteTimerSource()
	if source == nil {
		return nil, nil, nil
	}
	var candidates []brain.RemoteTimer
	if id, ok := strings.CutPrefix(ref, remoteTimerPrefix); ok {
		candidates = []brain.RemoteTimer{{ID: id}}
	} else {
		for _, t := range p.remoteTimerList() {
			if ref != "" && strings.EqualFold(strings.TrimSpace(t.Label), strings.TrimSpace(ref)) {
				candidates = append(candidates, t)
			}
		}
	}
	if len(candidates) != 1 {
		for _, t := range candidates {
			matches = append(matches, localTimer(t))
		}
		return nil, matches, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done, err := source.CancelRemoteTimer(ctx, candidates[0].ID)
	if err != nil {
		return nil, nil, err
	}
	t := localTimer(*done)
	return &t, []timers.Timer{t}, nil
}

func localTimer(t brain.RemoteTimer) timers.Timer {
	return timers.Timer{ID: remoteTimerPrefix + t.ID, Label: t.Label, DueAt: t.DueAt, Length: t.Length}
}
