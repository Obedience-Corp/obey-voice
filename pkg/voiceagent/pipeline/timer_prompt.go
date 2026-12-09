package pipeline

import (
	"context"
	"slices"
	"time"

	admissionpolicy "github.com/Obedience-Corp/obey-voice/pkg/voiceagent/admission"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/timers"
)

// duePrompt is a timer's prompt waiting for the host's next idle point.
type duePrompt struct {
	timers.Fired
	chime bool
	// shownAs labels the prompt's line in the chat.
	shownAs string
}

type duePromptKey struct{}

// promptFired shows a due prompt timer at once and keeps its prompt for the
// next idle point, where it runs as a turn for the persona that set it.
func (p *Pipeline) promptFired(f timers.Fired) {
	primary, _ := p.ttsProviders()
	sound := p.timerSound(p.canSpeak(primary))
	now := time.Now()
	if p.Timers != nil {
		now = p.Timers.Now()
	}
	p.emit(events.TimerFired{ID: f.ID, Label: f.Label, DueAt: f.DueAt, Late: f.Late, Message: promptFiredLine(f, now), Sound: sound, Prompt: f.Prompt})
	p.emitTimers()
	shownAs := "Scheduled"
	if f.Late >= timers.LateAfter {
		shownAs += " · due " + timers.SpokenClock(f.DueAt, now)
	}
	p.promptMu.Lock()
	defer p.promptMu.Unlock()
	// A repeating timer whose last prompt has not run yet keeps that one
	// waiting rather than stacking another behind it.
	for _, waiting := range p.duePrompts {
		if waiting.ID == f.ID {
			return
		}
	}
	p.duePrompts = append(p.duePrompts, duePrompt{Fired: f, chime: sound == events.TimerChime, shownAs: shownAs})
}

// dropDuePrompt forgets the prompt a cancelled timer left waiting, so a
// repeating timer runs no more once cancelled.
func (p *Pipeline) dropDuePrompt(id string) {
	p.promptMu.Lock()
	defer p.promptMu.Unlock()
	p.duePrompts = slices.DeleteFunc(p.duePrompts, func(d duePrompt) bool { return d.ID == id })
}

// DuePromptWaiting reports a timer's prompt waiting to run at the next idle point.
func (p *Pipeline) DuePromptWaiting() bool {
	p.promptMu.Lock()
	defer p.promptMu.Unlock()
	return len(p.duePrompts) > 0
}

func (p *Pipeline) takeDuePrompt() (duePrompt, bool) {
	p.promptMu.Lock()
	defer p.promptMu.Unlock()
	if len(p.duePrompts) == 0 {
		return duePrompt{}, false
	}
	next := p.duePrompts[0]
	p.duePrompts = p.duePrompts[1:]
	return next, true
}

// runDuePrompt sends a timer's prompt as a typed turn would be, answered by
// the persona that set it. The chat shows it as the timer's, and the turn
// offers no timer tool, so the prompt cannot set itself again.
func (p *Pipeline) runDuePrompt(ctx context.Context, due duePrompt) error {
	if due.chime && p.takeChime() {
		p.playTimerChime(ctx)
	}
	ctx = context.WithValue(ctx, duePromptKey{}, due)
	ctx = admissionpolicy.WithPersona(ctx, due.Persona)
	return p.RunTurnTextMode(ctx, "Scheduled request, now due: "+due.Prompt)
}

func duePromptFrom(ctx context.Context) (duePrompt, bool) {
	due, ok := ctx.Value(duePromptKey{}).(duePrompt)
	return due, ok
}

// takeChime reports whether the timer chime may play now.
func (p *Pipeline) takeChime() bool {
	a := p.Agency
	if a == nil {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.takeChimeLocked(time.Now())
}

// promptFiredLine is the notice a due prompt timer shows.
func promptFiredLine(f timers.Fired, now time.Time) string {
	what := f.Label
	if what == "" {
		what = f.Prompt
	}
	if f.Late >= timers.LateAfter {
		return "Scheduled prompt from " + timers.SpokenClock(f.DueAt, now) + ": " + what + "."
	}
	return "Scheduled prompt: " + what + "."
}

// scheduledLine is what the host says when a prompt timer is set.
func scheduledLine(t timers.Timer, now time.Time) string {
	what := t.Label
	if what == "" {
		what = t.Prompt
	}
	if t.Length > 0 {
		return "Scheduled in " + timers.SpokenLength(t.Length) + ": " + what + "."
	}
	return "Scheduled for " + timers.SpokenClock(t.DueAt, now) + ": " + what + "."
}
