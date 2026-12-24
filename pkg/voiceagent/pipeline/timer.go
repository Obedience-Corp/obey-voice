package pipeline

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/timers"
)

const (
	noTimersLine    = "You have no timers."
	noStopwatchLine = "No stopwatch is running."
)

// keepsTimers reports whether a turn may offer the timer tool: there is a
// scheduler, and an Agency to settle the call and speak what fires.
func (p *Pipeline) keepsTimers() bool { return p.Timers != nil && p.Agency != nil }

// StartTimers begins firing the user's timers; any that fell due while the
// app was closed fire now, once. A host calls it once its display listens
// for events; the first turn calls it otherwise. Later calls do nothing.
func (p *Pipeline) StartTimers() {
	if p == nil {
		return
	}
	p.bindRemoteTimers()
	if p.Timers == nil {
		return
	}
	if p.Timers.Start(p.timerFired, func(err error) { p.emit(events.Error{Stage: "timers", Message: err.Error()}) }) {
		p.emitTimers()
	}
}

// TimerViews is the pending timers, voice's own and the brain's, soonest
// first; nil when there are none to keep.
func (p *Pipeline) TimerViews() []events.TimerView {
	if p == nil {
		return nil
	}
	var views []events.TimerView
	if p.Timers != nil {
		for _, t := range p.Timers.List() {
			views = append(views, events.TimerView{ID: t.ID, Label: t.Label, DueAt: t.DueAt, Length: t.Length, Prompt: t.Prompt, Every: t.Every, Left: t.Left})
		}
	}
	views = append(views, p.remoteTimerViews()...)
	slices.SortStableFunc(views, func(a, b events.TimerView) int { return a.DueAt.Compare(b.DueAt) })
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
//
// A ref of "obey:<n>" names one of the brain's timers; a label that matches
// none of voice's timers is tried against the brain's.
func (p *Pipeline) CancelTimer(ref string) (*timers.Timer, []timers.Timer, error) {
	if p == nil || (p.Timers == nil && p.remoteTimerSource() == nil) {
		return nil, nil, errors.New("timers are not available")
	}
	if strings.HasPrefix(ref, remoteTimerPrefix) || p.Timers == nil {
		return p.cancelRemoteTimer(ref)
	}
	cancelled, matches, err := p.Timers.Cancel(ref)
	if cancelled != nil {
		p.dropDuePrompt(cancelled.ID)
		p.emitTimers()
	}
	if cancelled == nil && len(matches) == 0 && err == nil && ref != "" {
		return p.cancelRemoteTimer(ref)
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
	if p.Timers != nil || p.remoteTimerSource() != nil {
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
	p.announceTimer(f)
}

// announceTimer shows a due reminder at once and queues its chime and spoken
// line for the next pause. Voice's own timers and the brain's go through it.
func (p *Pipeline) announceTimer(f timers.Fired) {
	now := time.Now()
	if p.Timers != nil {
		now = p.Timers.Now()
	}
	message := firedLine(f, now)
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

// turnTimers is the keeper that carries out a turn's timer calls, nil where
// the turn keeps no timers. A prompt a timer carries is run by the persona
// answering the turn.
func (p *Pipeline) turnTimers(metrics *turnMetrics, keeps bool) brain.TimerKeeper {
	if !keeps {
		return nil
	}
	var cfg *config.Config
	if p.Agency != nil {
		cfg = p.Agency.currentConfig()
	}
	return &turnTimerKeeper{p: p, persona: briefPersonaID(metrics, cfg)}
}

// turnTimerKeeper carries out one turn's timer calls, in the model's tool
// rounds, and keeps the turn within the cap on how often its timers fire.
type turnTimerKeeper struct {
	p       *Pipeline
	persona string

	mu      sync.Mutex
	firings int
}

// Settle carries out req and returns what the model reads: the line a
// person would have heard, then the host's note, with numbers and due times,
// when it has one.
func (k *turnTimerKeeper) Settle(ctx context.Context, req *brain.TimerRequest) (result, line string) {
	if ctx.Err() != nil {
		return "error: the turn was stopped, so no timer was changed", ""
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	line, note := k.p.settleRequest(req, k.p.Timers.Now(), k.persona, &k.firings)
	if note == "" || note == line {
		return line, line
	}
	return line + " " + note, line
}

// settleRequest carries out one timer request and returns the line the user
// hears, and the tool result kept for the model when it says more.
// firings counts how often the timers this turn set will fire, against the
// cap.
func (p *Pipeline) settleRequest(req *brain.TimerRequest, now time.Time, persona string, firings *int) (line, note string) {
	switch req.Action {
	case brain.TimerSet:
		return p.setTimer(req, now, persona, firings)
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
		if len(req.IDs) > 1 {
			return p.cancelTimers(req.IDs, now), ""
		}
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

// maxTimerFirings caps how many times the timers one set makes may go off,
// counting each time a repeating one does, so a mistaken request cannot fill
// the day. A repeat given no end goes off as many times as the cap leaves.
const maxTimerFirings = 100

// setTimer sets the timers a set asks for. Of several, it sets those it can
// read and says which it could not; past the cap it sets none.
func (p *Pipeline) setTimer(req *brain.TimerRequest, now time.Time, persona string, spent *int) (line, note string) {
	items := req.Batch
	if len(items) == 0 {
		items = []brain.TimerRequest{*req}
	}
	planned := make([]timers.Timer, 0, len(items))
	var open []int
	var problems []string
	firings := 0
	for i := range items {
		t, unended, why, noun := p.planTimer(&items[i], now, persona)
		if why != "" {
			if len(items) == 1 {
				return why + ", so no " + noun + " was set.", ""
			}
			name := items[i].Label
			if name == "" {
				name = "one"
			}
			problems = append(problems, fmt.Sprintf("%s, so %s was not set.", why, name))
			continue
		}
		if unended {
			open = append(open, len(planned))
			firings++
		} else {
			firings += max(t.Left, 1)
		}
		planned = append(planned, t)
	}
	budget := maxTimerFirings - *spent
	if firings > budget {
		if *spent > 0 {
			return fmt.Sprintf("That would go off %d times, and only %d more are allowed this turn out of %d, so no timer was set.", firings, max(budget, 0), maxTimerFirings), ""
		}
		return fmt.Sprintf("That would go off %d times, and I can set at most %d at once, so no timer was set.", firings, maxTimerFirings), ""
	}
	// Repeats given no end share what the cap leaves.
	for _, i := range open {
		planned[i].Left = 1 + (budget-firings)/len(open)
	}
	var added []timers.Timer
	if len(planned) > 0 {
		var err error
		if added, err = p.Timers.AddAll(planned); err != nil {
			p.emit(events.Error{Stage: "timers", Message: err.Error()})
			return "I couldn't save that timer.", ""
		}
		for _, t := range added {
			*spent += max(t.Left, 1)
		}
		p.emitTimers()
	}
	switch {
	case len(added) == 0:
		line = "No timer was set."
	case len(added) == 1:
		line = setLine(added[0], now)
	default:
		line = setManyLine(added, now)
	}
	if len(problems) > 0 {
		line += " " + strings.Join(problems, " ")
		note = line
	}
	if len(added) > 0 {
		note = strings.TrimSpace(setNote(added, now) + " " + strings.Join(problems, " "))
	}
	return line, note
}

// planTimer reads one set into the timer it makes. open is a repeat given no
// end. why is what stops it being set, and noun what it would have been.
func (p *Pipeline) planTimer(req *brain.TimerRequest, now time.Time, persona string) (t timers.Timer, open bool, why, noun string) {
	t = timers.Timer{Label: req.Label, Prompt: req.Prompt, Persona: persona}
	if req.Every != "" {
		every, err := timers.ParseIn(req.Every)
		if err != nil {
			return t, false, fmt.Sprintf("I couldn't read %s as a length of time", req.Every), "timer"
		}
		if every < time.Minute {
			return t, false, "A timer can repeat at most once a minute", "timer"
		}
		t.Every = every
	}
	switch {
	case req.In != "":
		d, err := timers.ParseIn(req.In)
		if err != nil {
			return t, false, fmt.Sprintf("I couldn't read %s as a length of time", req.In), "timer"
		}
		t.DueAt, t.Length = now.Add(d), d
	case req.At != "":
		at, err := timers.ParseAt(req.At, now, p.Timers.Location())
		if errors.Is(err, timers.ErrPast) {
			return t, false, capitalize(req.At) + " has already passed", "reminder"
		}
		if err != nil {
			return t, false, fmt.Sprintf("I couldn't read %s as a time", req.At), "reminder"
		}
		t.DueAt = at
	default:
		t.DueAt, t.Length = now.Add(t.Every), t.Every
	}
	if !t.Repeats() {
		return t, false, "", ""
	}
	var end time.Time
	switch {
	case req.Count > 0:
		t.Left = req.Count
		return t, false, "", ""
	case req.Until != "":
		at, err := timers.ParseAt(req.Until, now, p.Timers.Location())
		if errors.Is(err, timers.ErrPast) {
			return t, false, capitalize(req.Until) + " has already passed", "timer"
		}
		if err != nil {
			return t, false, fmt.Sprintf("I couldn't read %s as a time", req.Until), "timer"
		}
		end = at
	case req.For != "":
		d, err := timers.ParseIn(req.For)
		if err != nil {
			return t, false, fmt.Sprintf("I couldn't read %s as a length of time", req.For), "timer"
		}
		end = now.Add(d)
	default:
		return t, true, "", ""
	}
	if end.Before(t.DueAt) {
		return t, false, "That repeat ends before it would first go off", "timer"
	}
	t.Left = int(end.Sub(t.DueAt)/t.Every) + 1
	return t, false, "", ""
}

// setLine is what the host says when one timer is set.
func setLine(t timers.Timer, now time.Time) string {
	if t.Repeats() && t.Left > 1 {
		schedule := fmt.Sprintf("every %s until %s", timers.SpokenLength(t.Every), timers.SpokenClock(t.LastAt(), now))
		if t.Prompt != "" {
			return fmt.Sprintf("Scheduled %d times, %s: %s.", t.Left, schedule, promptName(t))
		}
		kind := "timers"
		if t.Length == 0 {
			kind = "reminders"
		}
		line := fmt.Sprintf("Set %d %s, %s", t.Left, kind, schedule)
		if t.Label != "" {
			line += ": " + t.Label
		}
		return line + "."
	}
	if t.Prompt != "" {
		return scheduledLine(t, now)
	}
	var line string
	if t.Length > 0 {
		line = "Timer set for " + timers.SpokenLength(t.Length)
	} else {
		line = "Reminder set for " + timers.SpokenClock(t.DueAt, now)
	}
	if t.Label != "" {
		line += ": " + t.Label
	}
	return line + "."
}

// setManyLine is what the host says when one set makes several timers: how
// many, and the first few by name. Prompts are never read out.
func setManyLine(list []timers.Timer, now time.Time) string {
	kind := "reminders"
	names := make([]string, 0, len(list))
	for _, t := range list {
		if t.Length > 0 || t.Prompt != "" {
			kind = "timers"
		}
		name := t.Label
		if name == "" {
			name = strings.TrimPrefix(timerName(t, now), "the ")
		}
		if t.Repeats() && t.Left > 1 {
			name += " every " + timers.SpokenLength(t.Every)
		}
		names = append(names, name)
	}
	const shown = 3
	if len(names) > shown+1 {
		names = append(names[:shown], fmt.Sprintf("%d more", len(list)-shown))
	}
	return fmt.Sprintf("Set %d %s: %s.", len(list), kind, andList(names))
}

// setNote is the tool result a set keeps for the model.
func setNote(list []timers.Timer, now time.Time) string {
	var parts []string
	prompt, repeats := false, false
	for _, t := range list {
		part := fmt.Sprintf("Timer %s is set, due %s.", t.ID, timers.SpokenClock(t.DueAt, now))
		if t.Repeats() && t.Left > 1 {
			repeats = true
			part += fmt.Sprintf(" It repeats every %s, %d times in all, the last at %s.", timers.SpokenLength(t.Every), t.Left, timers.SpokenClock(t.LastAt(), now))
		}
		prompt = prompt || t.Prompt != ""
		parts = append(parts, part)
	}
	switch {
	case prompt && repeats:
		parts = append(parts, "Its prompt is sent to you each time it goes off; do not carry it out now, and do not set more timers for it.")
	case prompt:
		parts = append(parts, "Its prompt is sent to you then; do not carry it out now.")
	}
	return strings.Join(parts, " ")
}

func promptName(t timers.Timer) string {
	if t.Label != "" {
		return t.Label
	}
	return t.Prompt
}

// andList joins items as a sentence does: "a", "a and b", "a, b and c".
func andList(items []string) string {
	if n := len(items); n > 1 {
		return strings.Join(items[:n-1], ", ") + " and " + items[n-1]
	}
	return strings.Join(items, "")
}

// cancelTimers cancels each timer a cancel names, and says which it did and
// which it could not find.
func (p *Pipeline) cancelTimers(ids []string, now time.Time) string {
	var done, missing, unclear []string
	for _, id := range ids {
		cancelled, matches, err := p.CancelTimer(id)
		switch {
		case err != nil:
			p.emit(events.Error{Stage: "timers", Message: err.Error()})
			unclear = append(unclear, id)
		case cancelled != nil:
			done = append(done, timerName(*cancelled, now))
		case len(matches) > 1:
			unclear = append(unclear, id)
		default:
			if stopped, _, serr := p.StopStopwatch(id); serr == nil && stopped != nil {
				done = append(done, "the stopwatch at "+timers.SpokenLength(stopped.Elapsed(now)))
				continue
			}
			missing = append(missing, id)
		}
	}
	var sentences []string
	if len(done) > 0 {
		sentences = append(sentences, "Cancelled "+andList(done)+".")
	}
	if len(missing) > 0 {
		sentences = append(sentences, "I have no timer matching "+strings.Join(missing, " or ")+".")
	}
	if len(unclear) > 0 {
		sentences = append(sentences, "I couldn't tell which timer "+strings.Join(unclear, " or ")+" meant, so it was left.")
	}
	return strings.Join(sentences, " ")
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
	line := "number " + t.ID + ", " + name + ", " + timers.SpokenLength(t.DueAt.Sub(now)) + " left"
	if t.Repeats() && t.Left > 1 {
		line += ", then every " + timers.SpokenLength(t.Every) + " until " + timers.SpokenClock(t.LastAt(), now)
	}
	return line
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
