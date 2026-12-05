package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/timers"
)

const (
	timerNotLiveNotice = "A timer request arrived after its turn stopped, so no timer was changed."
	timerUnreadable    = "I couldn't read that timer request."
	noTimersLine       = "You have no timers."
	noStopwatchLine    = "No stopwatch is running."
)

// keepsTimers reports whether a turn may offer the timer tool: there is a
// scheduler, and an Agency to settle the call and speak what fires.
func (p *Pipeline) keepsTimers() bool { return p.Timers != nil && p.Agency != nil }

// StartTimers begins firing the user's timers; any that fell due while the
// app was closed fire now, once. A host calls it once its display listens
// for events; the first turn calls it otherwise. Later calls do nothing.
func (p *Pipeline) StartTimers() {
	if p == nil || p.Timers == nil {
		return
	}
	if p.Timers.Start(p.timerFired, func(err error) { p.emit(events.Error{Stage: "timers", Message: err.Error()}) }) {
		p.emitTimers()
	}
}

// TimerViews is the pending timers, soonest first; nil without a scheduler.
func (p *Pipeline) TimerViews() []events.TimerView {
	if p == nil || p.Timers == nil {
		return nil
	}
	list := p.Timers.List()
	views := make([]events.TimerView, len(list))
	for i, t := range list {
		views[i] = events.TimerView{ID: t.ID, Label: t.Label, DueAt: t.DueAt, Length: t.Length, Prompt: t.Prompt}
	}
	return views
}

// StopwatchViews is the running stopwatches, the first started first; nil
// without a scheduler.
func (p *Pipeline) StopwatchViews() []events.StopwatchView {
	if p == nil || p.Timers == nil {
		return nil
	}
	list := p.Timers.Stopwatches()
	views := make([]events.StopwatchView, len(list))
	for i, w := range list {
		views[i] = events.StopwatchView{ID: w.ID, Label: w.Label, StartedAt: w.StartedAt}
	}
	return views
}

// StartStopwatch starts a stopwatch, as the timer tool does.
func (p *Pipeline) StartStopwatch(label string) (timers.Stopwatch, error) {
	if p == nil || p.Timers == nil {
		return timers.Stopwatch{}, errors.New("timers are not available")
	}
	w, err := p.Timers.StartStopwatch(label)
	if err == nil {
		p.emitTimers()
	}
	return w, err
}

// StopStopwatch stops the one stopwatch ref names, by number or label, or
// the only one running when ref is empty. With several matches it stops none
// and returns them.
func (p *Pipeline) StopStopwatch(ref string) (*timers.Stopwatch, []timers.Stopwatch, error) {
	if p == nil || p.Timers == nil {
		return nil, nil, errors.New("timers are not available")
	}
	stopped, matches, err := p.Timers.StopStopwatch(ref)
	if stopped != nil {
		p.emitTimers()
	}
	return stopped, matches, err
}

// CancelTimer cancels the one timer ref names, by number or label, as the
// timer tool does. With several matches it cancels none and returns them.
func (p *Pipeline) CancelTimer(ref string) (*timers.Timer, []timers.Timer, error) {
	if p == nil || p.Timers == nil {
		return nil, nil, errors.New("timers are not available")
	}
	cancelled, matches, err := p.Timers.Cancel(ref)
	if cancelled != nil {
		p.emitTimers()
	}
	return cancelled, matches, err
}

// EditTimer changes the one timer ref names, by number or label, in place, as
// the timer tool's edit does. With several matches it changes none and
// returns them.
func (p *Pipeline) EditTimer(ref string, change func(timers.Timer) timers.Timer) (before, after *timers.Timer, matches []timers.Timer, err error) {
	if p == nil || p.Timers == nil {
		return nil, nil, nil, errors.New("timers are not available")
	}
	before, after, matches, err = p.Timers.Edit(ref, change)
	if after != nil {
		p.emitTimers()
	}
	return before, after, matches, err
}

// emitTimers shows the pending timers after a change.
func (p *Pipeline) emitTimers() {
	if p.Timers != nil {
		p.emit(events.TimersChanged{Timers: p.TimerViews(), Stopwatches: p.StopwatchViews()})
	}
}

// timerFired shows a due timer at once and queues its announcement for the
// next pause, the way a finished job's summary is spoken, after the timer
// chime.
func (p *Pipeline) timerFired(f timers.Fired) {
	if f.Prompt != "" {
		p.promptFired(f)
		return
	}
	message := firedLine(f, p.Timers.Now())
	a := p.Agency
	primary, _ := p.ttsProviders()
	spoken := a != nil && !a.workEnabled() && p.canSpeak(primary)
	sound := p.timerSound(spoken)
	p.emit(events.TimerFired{ID: f.ID, Label: f.Label, DueAt: f.DueAt, Late: f.Late, Message: message, Sound: sound})
	p.emitTimers()
	if !spoken {
		return
	}
	a.enqueueAnnouncement("timer:"+f.ID, message, sound == events.TimerChime)
	go a.tryFlushPending()
}

// timerSound is how a due timer is heard: the chime before its spoken line,
// or the display's bell when nothing will be said.
func (p *Pipeline) timerSound(spoken bool) events.TimerSound {
	switch {
	case !p.TimerSound || p.OutputMuted():
		return events.TimerSilent
	case spoken:
		return events.TimerChime
	}
	return events.TimerBell
}

// handleTimer settles the timer call a live turn ended at and speaks one line
// of the host's after whatever the persona had already said.
func (p *Pipeline) handleTimer(ctx context.Context, turn *turnConductor, metrics *turnMetrics) {
	call := metrics.timerCall
	stale := ctx.Err() != nil || metrics.interrupted || metrics.speechStopped()
	if call != nil {
		if spoken := strings.TrimSpace(brain.CleanForVoice(call.Spoken)); spoken != "" {
			if !metrics.controlSpoken && !stale {
				p.speakUnrecorded(ctx, turn, metrics, speakableFromResponse(p.gateForSpeech(spoken, metrics), responseMentionName(ctx)))
			}
			if metrics.routedSpeech != nil {
				*metrics.routedSpeech = append(*metrics.routedSpeech, spoken)
			}
		}
	}
	if stale {
		p.emit(events.Info{Message: timerNotLiveNotice})
		return
	}
	line, result := p.settleTimer(call, metrics.response.PersonaID)
	if call != nil && call.Request != nil {
		if result == "" {
			result = line
		}
		metrics.routedTool = &routedToolCall{call: timerTurnCall(call.Request, metrics.response.ResponseID), result: result}
	}
	if err := p.speakStandalone(ctx, turn, metrics, line); err != nil {
		p.emit(events.Info{Message: fmt.Sprintf("timer speech failed: %v", err)})
	}
}

// settleTimer carries out a timer call and returns the line the user hears,
// and the tool result kept for the model when it says more than that line.
// persona is who made the call, and runs a prompt the timer carries.
func (p *Pipeline) settleTimer(call *brain.TimerCall, persona string) (line, note string) {
	if call == nil || call.Request == nil || p.Timers == nil {
		if call != nil && call.Refusal == brain.TimerMalformed {
			return timerUnreadable, ""
		}
		return controlFailedLine, ""
	}
	now := p.Timers.Now()
	req := call.Request
	switch req.Action {
	case brain.TimerSet:
		return p.setTimer(req, now, persona)
	case brain.TimerList:
		return listLine(p.Timers.List(), p.Timers.Stopwatches(), now), ""
	case brain.StopwatchStart:
		w, err := p.StartStopwatch(req.Label)
		if err != nil {
			p.emit(events.Error{Stage: "timers", Message: err.Error()})
			return "I couldn't start the stopwatch.", ""
		}
		line = "Stopwatch started."
		if w.Label != "" {
			line = "Stopwatch started: " + w.Label + "."
		}
		return line, fmt.Sprintf("Stopwatch %s started at %s.", w.ID, timers.SpokenClock(w.StartedAt, now))
	case brain.StopwatchStop:
		stopped, matches, err := p.StopStopwatch(req.ID)
		switch {
		case err != nil:
			p.emit(events.Error{Stage: "timers", Message: err.Error()})
			return "I couldn't stop the stopwatch.", ""
		case stopped != nil:
			return stoppedLine(*stopped, now), ""
		case len(matches) > 1:
			return "Which one? " + capitalize(listedStopwatches(matches, now)) + ".", ""
		case req.ID == "" || len(p.Timers.Stopwatches()) == 0:
			return noStopwatchLine, ""
		}
		return fmt.Sprintf("I have no stopwatch matching %s.", req.ID), ""
	case brain.TimerEdit:
		return p.editTimer(req, now, persona)
	case brain.TimerCancel:
		cancelled, matches, err := p.CancelTimer(req.ID)
		if err == nil && cancelled == nil && len(matches) == 0 && req.ID != "" {
			// A cancel naming a stopwatch stops it: numbers are shared, so
			// the model reaching for cancel cannot mean a timer here.
			if stopped, _, serr := p.StopStopwatch(req.ID); serr == nil && stopped != nil {
				return stoppedLine(*stopped, now), ""
			}
		}
		switch {
		case err != nil:
			p.emit(events.Error{Stage: "timers", Message: err.Error()})
			return "I couldn't cancel that timer.", ""
		case cancelled != nil:
			return "Cancelled " + timerName(*cancelled, now) + ".", ""
		case len(matches) > 1:
			return "Which one? " + capitalize(listedTimers(matches, now)) + ".", ""
		case req.ID == "" || len(p.Timers.List()) == 0:
			return noTimersLine, ""
		}
		return fmt.Sprintf("I have no timer matching %s.", req.ID), ""
	}
	return controlFailedLine, ""
}

func (p *Pipeline) setTimer(req *brain.TimerRequest, now time.Time, persona string) (line, note string) {
	var due time.Time
	var length time.Duration
	if req.In != "" {
		d, err := timers.ParseIn(req.In)
		if err != nil {
			return fmt.Sprintf("I couldn't read %s as a length of time, so no timer was set.", req.In), ""
		}
		due, length = now.Add(d), d
	} else {
		at, err := timers.ParseAt(req.At, now, p.Timers.Location())
		if errors.Is(err, timers.ErrPast) {
			return fmt.Sprintf("%s has already passed, so no reminder was set.", capitalize(req.At)), ""
		}
		if err != nil {
			return fmt.Sprintf("I couldn't read %s as a time, so no reminder was set.", req.At), ""
		}
		due = at
	}
	t, err := p.Timers.Add(timers.Timer{DueAt: due, Label: req.Label, Length: length, Prompt: req.Prompt, Persona: persona})
	if err != nil {
		p.emit(events.Error{Stage: "timers", Message: err.Error()})
		return "I couldn't save that timer.", ""
	}
	p.emitTimers()
	note = fmt.Sprintf("Timer %s is set, due %s.", t.ID, timers.SpokenClock(t.DueAt, now))
	if t.Prompt != "" {
		return scheduledLine(t, now), fmt.Sprintf("Timer %s is set, due %s. Its prompt is sent to you then; do not carry it out now.", t.ID, timers.SpokenClock(t.DueAt, now))
	}
	if length > 0 {
		line = "Timer set for " + timers.SpokenLength(length)
	} else {
		line = "Reminder set for " + timers.SpokenClock(t.DueAt, now)
	}
	if t.Label != "" {
		line += ": " + t.Label
	}
	return line + ".", note
}

// editTimer changes the fields an edit gives and says what changed. A new
// prompt is run by persona, who asked for it.
func (p *Pipeline) editTimer(req *brain.TimerRequest, now time.Time, persona string) (line, note string) {
	if req.In == "" && req.At == "" && req.Label == "" && req.Prompt == "" {
		return editNothingLine, ""
	}
	var due time.Time
	var length time.Duration
	switch {
	case req.In != "":
		d, err := timers.ParseIn(req.In)
		if err != nil {
			return fmt.Sprintf("I couldn't read %s as a length of time, so no timer was changed.", req.In), ""
		}
		due, length = now.Add(d), d
	case req.At != "":
		at, err := timers.ParseAt(req.At, now, p.Timers.Location())
		if errors.Is(err, timers.ErrPast) {
			return fmt.Sprintf("%s has already passed, so no timer was changed.", capitalize(req.At)), ""
		}
		if err != nil {
			return fmt.Sprintf("I couldn't read %s as a time, so no timer was changed.", req.At), ""
		}
		due = at
	}
	before, after, matches, err := p.EditTimer(req.ID, func(t timers.Timer) timers.Timer {
		if !due.IsZero() {
			t.DueAt, t.Length = due, length
		}
		if req.Label != "" {
			t.Label = req.Label
		}
		if req.Prompt != "" {
			t.Prompt = req.Prompt
			if persona != "" {
				t.Persona = persona
			}
		}
		return t
	})
	switch {
	case err != nil:
		p.emit(events.Error{Stage: "timers", Message: err.Error()})
		return "I couldn't change that timer.", ""
	case after != nil:
		note = fmt.Sprintf("Timer %s is now due %s.", after.ID, timers.SpokenClock(after.DueAt, now))
		if req.Prompt != "" {
			note += " Its prompt is sent to you then; do not carry it out now."
		}
		return editedLine(req, *before, *after, now), note
	case len(matches) > 1:
		return "Which one? " + capitalize(listedTimers(matches, now)) + ".", ""
	case req.ID == "" || len(p.Timers.List()) == 0:
		return noTimersLine, ""
	}
	return fmt.Sprintf("I have no timer matching %s.", req.ID), ""
}

const editNothingLine = "Say what to change about the timer: a new time, name or prompt."

// editedLine says what an edit changed: "Moved the timer for tea to 3:15 PM
// and renamed it to laundry."
func editedLine(req *brain.TimerRequest, before, after timers.Timer, now time.Time) string {
	var clauses []string
	subject := func() string {
		if len(clauses) == 0 {
			return timerName(before, now)
		}
		return "it"
	}
	switch {
	case req.In != "":
		clauses = append(clauses, "reset "+subject()+" to "+timers.SpokenLength(after.Length))
	case req.At != "":
		clauses = append(clauses, "moved "+subject()+" to "+timers.SpokenClock(after.DueAt, now))
	}
	if req.Label != "" {
		clauses = append(clauses, "renamed "+subject()+" to "+after.Label)
	}
	if req.Prompt != "" {
		clauses = append(clauses, "gave "+subject()+" a new prompt: "+after.Prompt)
	}
	line := clauses[0]
	if n := len(clauses); n > 1 {
		line = strings.Join(clauses[:n-1], ", ") + " and " + clauses[n-1]
	}
	return capitalize(line) + "."
}

// firedLine is what a due timer says.
func firedLine(f timers.Fired, now time.Time) string {
	if f.Late >= timers.LateAfter {
		if f.Label == "" {
			return "Reminder from " + timers.SpokenClock(f.DueAt, now) + "."
		}
		return "Reminder from " + timers.SpokenClock(f.DueAt, now) + ": " + f.Label + "."
	}
	switch {
	case f.Label != "" && f.Length > 0:
		return "Timer: " + f.Label + "."
	case f.Label != "":
		return "Reminder: " + f.Label + "."
	case f.Length > 0:
		return "Your " + adjectiveLength(f.Length) + " timer is done."
	}
	return "Reminder for " + timers.SpokenClock(f.DueAt, now) + "."
}

// listLine reads out the pending timers, soonest first, then the running
// stopwatches.
func listLine(list []timers.Timer, watches []timers.Stopwatch, now time.Time) string {
	var counts, parts []string
	switch len(list) {
	case 0:
	case 1:
		counts = append(counts, "One timer")
	default:
		counts = append(counts, fmt.Sprintf("%d timers", len(list)))
	}
	switch len(watches) {
	case 0:
	case 1:
		counts = append(counts, "one stopwatch")
	default:
		counts = append(counts, fmt.Sprintf("%d stopwatches", len(watches)))
	}
	if len(counts) == 0 {
		return noTimersLine
	}
	if len(list) > 0 {
		parts = append(parts, listedTimers(list, now))
	}
	if len(watches) > 0 {
		parts = append(parts, listedStopwatches(watches, now))
	}
	return capitalize(strings.Join(counts, " and ")) + ": " + strings.Join(parts, "; ") + "."
}

func listedStopwatches(list []timers.Stopwatch, now time.Time) string {
	parts := make([]string, len(list))
	for i, w := range list {
		name := "stopwatch"
		if w.Label != "" {
			name = "stopwatch for " + w.Label
		}
		parts[i] = "number " + w.ID + ", " + name + ", " + timers.SpokenLength(w.Elapsed(now)) + " so far"
	}
	return strings.Join(parts, "; ")
}

// stoppedLine is what stopping a stopwatch says: how long it ran.
func stoppedLine(w timers.Stopwatch, now time.Time) string {
	ran := timers.SpokenLength(w.Elapsed(now))
	if w.Label != "" {
		return "Stopped the stopwatch for " + w.Label + " at " + ran + "."
	}
	return "Stopped the stopwatch at " + ran + "."
}

func listedTimers(list []timers.Timer, now time.Time) string {
	parts := make([]string, len(list))
	for i, t := range list {
		parts[i] = listedTimer(t, now)
	}
	return strings.Join(parts, "; ")
}

func listedTimer(t timers.Timer, now time.Time) string {
	name := t.Label
	if name == "" {
		name = strings.TrimPrefix(timerName(t, now), "the ")
	}
	return "number " + t.ID + ", " + name + ", " + timers.SpokenLength(t.DueAt.Sub(now)) + " left"
}

// timerName names a timer in a sentence: "the timer for tea", "the 10
// minute timer", "the 3:00 PM reminder".
func timerName(t timers.Timer, now time.Time) string {
	kind := "reminder"
	if t.Length > 0 {
		kind = "timer"
	}
	switch {
	case t.Label != "":
		return "the " + kind + " for " + t.Label
	case t.Length > 0:
		return "the " + adjectiveLength(t.Length) + " timer"
	}
	return "the " + timers.SpokenClock(t.DueAt, now) + " reminder"
}

var singularUnits = strings.NewReplacer("hours", "hour", "minutes", "minute", "seconds", "second")

func adjectiveLength(d time.Duration) string { return singularUnits.Replace(timers.SpokenLength(d)) }

// timerTurnCall is a timer request as the model's tool call, for history.
func timerTurnCall(req *brain.TimerRequest, responseID string) brain.TurnToolCall {
	args := map[string]string{"action": string(req.Action)}
	for key, value := range map[string]string{"in": req.In, "at": req.At, "label": req.Label, "prompt": req.Prompt, "id": req.ID} {
		if value != "" {
			args[key] = value
		}
	}
	encoded, _ := json.Marshal(args)
	id := "timer"
	if responseID != "" {
		id += "-" + responseID
	}
	return brain.TurnToolCall{ID: id, Name: "timer", Arguments: string(encoded)}
}
