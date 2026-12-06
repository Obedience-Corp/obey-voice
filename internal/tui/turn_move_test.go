package tui

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/job"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
)

// workingPersona keeps the shared history. A line with "HOLD" in it gets a
// first sentence, then waits for release before it finishes with last; any
// other line is answered with reply.
type workingPersona struct {
	reply, last string
	release     chan struct{}
	held        chan struct{}

	mu      sync.Mutex
	turns   []brain.Turn
	holdCtx context.Context
}

func newWorkingPersona(reply string) *workingPersona {
	return &workingPersona{reply: reply, last: "Found three files.", release: make(chan struct{}), held: make(chan struct{})}
}

func (b *workingPersona) ThinkStream(ctx context.Context, input string, opts brain.StreamOptions) (*brain.Stream, error) {
	out, done := make(chan string), make(chan brain.StreamResult, 1)
	send := func(text string) bool {
		select {
		case out <- text:
			return true
		case <-ctx.Done():
			return false
		}
	}
	go func() {
		defer close(done)
		defer close(out)
		reply := b.reply
		if strings.Contains(input, "HOLD") {
			if !send("Working on it. ") {
				done <- brain.StreamResult{Err: ctx.Err()}
				return
			}
			b.mu.Lock()
			b.holdCtx = ctx
			b.mu.Unlock()
			close(b.held)
			select {
			case <-ctx.Done():
				done <- brain.StreamResult{Err: ctx.Err()}
				return
			case <-b.release:
			}
			reply = b.last
		}
		if !send(reply) {
			done <- brain.StreamResult{Err: ctx.Err()}
			return
		}
		b.mu.Lock()
		b.turns = append(b.turns, brain.Turn{Role: "user", Content: input}, brain.Turn{Role: "assistant", Content: reply})
		b.mu.Unlock()
		done <- brain.StreamResult{}
	}()
	return &brain.Stream{Chunks: out, Done: done}, nil
}

func (b *workingPersona) ThinkFull(context.Context, string, brain.StreamOptions) (string, error) {
	return "", errors.New("not used")
}

func (b *workingPersona) History() []brain.Turn {
	b.mu.Lock()
	defer b.mu.Unlock()
	return brain.CloneTurns(b.turns)
}
func (b *workingPersona) ClearHistory() { b.LoadHistory(nil) }
func (b *workingPersona) LoadHistory(turns []brain.Turn) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.turns = brain.CloneTurns(turns)
}
func (b *workingPersona) ContinuitySnapshot() brain.ContinuitySnapshot {
	turns := b.History()
	return brain.ContinuitySnapshot{Canonical: turns, Working: brain.CloneTurns(turns)}
}
func (b *workingPersona) ImportContinuity(s brain.ContinuitySnapshot) error {
	b.LoadHistory(s.Canonical)
	return nil
}
func (b *workingPersona) AppendAssistantResponseWithIdentity(text string, identity brain.TurnIdentity) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.turns = append(b.turns, brain.Turn{Role: "assistant", Content: text, PersonaID: identity.PersonaID, PersonaDisplayName: identity.PersonaDisplayName})
	return nil
}

func (b *workingPersona) holdErr() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.holdCtx == nil {
		return nil
	}
	return b.holdCtx.Err()
}

// twoPersonaChat is a real conversation screen over a pipeline whose Anika
// persona works on held lines and whose Obey persona is selected by a line
// starting "Hey Obey". As the persona selector does, admission gives Anika a
// fresh provider while her old one runs a moved request.
type twoPersonaChat struct {
	t            *testing.T
	p            *pipeline.Pipeline
	anika, obey  *workingPersona
	program      *tea.Program
	views        chan string
	replies      chan events.ResponseReady
	jobsFinished chan events.JobFinished
	jobs         *job.Table
}

func newTwoPersonaChat(t *testing.T) *twoPersonaChat {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	c := &twoPersonaChat{t: t, anika: newWorkingPersona("Noted."), obey: newWorkingPersona("It is noon."),
		views: make(chan string, 1), replies: make(chan events.ResponseReady, 8), jobsFinished: make(chan events.JobFinished, 4)}
	bus := events.NewBus()
	c.p = &pipeline.Pipeline{Brain: c.anika, Events: bus}
	if err := c.p.BeginConversationIdentity("two-persona"); err != nil {
		t.Fatal(err)
	}
	jobs := job.NewTable(ctx)
	c.jobs = jobs
	pipeline.NewAgency(c.p, jobs, nil, &config.Config{AgentName: "Anika", ActivePersona: "anika"}, nil).Wire()
	c.p.MovesTurns = true
	c.p.AdmitInput = func(_ context.Context, input string, _ bool) (pipeline.ResponseAdmission, error) {
		switch {
		case strings.HasPrefix(input, "Hey Obey") && c.p.Brain == brain.Provider(c.anika):
			if err := c.p.ReplaceConversationBrain(c.obey, nil, &config.Config{AgentName: "Obey", ActivePersona: "obey"}, nil); err != nil {
				return pipeline.ResponseAdmission{}, err
			}
		case c.p.LiveBrainBusy():
			if err := c.p.ReplaceConversationBrain(newWorkingPersona(c.anika.reply), nil, &config.Config{AgentName: "Anika", ActivePersona: "anika"}, nil); err != nil {
				return pipeline.ResponseAdmission{}, err
			}
		}
		envelope := events.ResponseEnvelope{SessionID: "two-persona", ResponseID: input, PersonaID: "anika", DisplayName: "Anika"}
		if c.p.Brain == brain.Provider(c.obey) {
			envelope.PersonaID, envelope.DisplayName = "obey", "Obey"
		}
		return pipeline.ResponseAdmission{Request: input, Envelope: envelope}, nil
	}
	events.Subscribe(bus, func(e events.ResponseReady) { c.replies <- e })
	events.Subscribe(bus, func(e events.JobFinished) { c.jobsFinished <- e })

	var turns sync.WaitGroup
	h := &startedTerminal{recoveryTerminal: recoveryTerminal{model: sizedConversation(t, 100, 40), views: c.views},
		deps: conversationDeps{runner: c.p, bus: bus, ctx: ctx, wg: &turns, workScope: c.p.ConversationScope}}
	c.program = tea.NewProgram(h, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithContext(ctx), tea.WithoutSignalHandler())
	done := make(chan error, 1)
	go func() { _, err := c.program.Run(); done <- err }()
	c.program.Send(tea.WindowSizeMsg{Width: 100, Height: 40})
	t.Cleanup(func() {
		select {
		case <-c.anika.release:
		default:
			close(c.anika.release)
		}
		cancel()
		c.program.Quit()
		if err := <-done; err != nil && !errors.Is(err, tea.ErrProgramKilled) && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		turns.Wait()
		jobs.Close()
	})
	return c
}

// startedTerminal attaches the conversation screen to its pipeline's events
// as the app does when a conversation opens.
type startedTerminal struct {
	recoveryTerminal
	deps conversationDeps
}

func (h *startedTerminal) Init() tea.Cmd { return h.model.startConversation(h.deps) }
func (h *startedTerminal) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := h.recoveryTerminal.Update(msg)
	return h, cmd
}

func (c *twoPersonaChat) send(text string) {
	c.program.Send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)})
	c.program.Send(tea.KeyMsg{Type: tea.KeyEnter})
}

func (c *twoPersonaChat) reply(persona string) events.ResponseReady {
	c.t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case e := <-c.replies:
			if e.Envelope != nil && e.Envelope.PersonaID == persona && strings.TrimSpace(e.Response) != "" && !e.Interrupted && e.ContinuedAs == "" {
				return e
			}
		case <-timeout:
			c.t.Fatalf("no reply from %s", persona)
			return events.ResponseReady{}
		}
	}
}

// waitView waits until the conversation screen shows text in a reply under
// speaker's name.
func (c *twoPersonaChat) waitView(speaker, text string) {
	c.t.Helper()
	timeout := time.After(10 * time.Second)
	last := ""
	for {
		select {
		case view := <-c.views:
			last = view
			if speakerOf(view, text) == speaker {
				return
			}
		case <-timeout:
			c.t.Fatalf("screen never showed %q under %s:\n%s", text, speaker, last)
		}
	}
}

// waitScreen waits for a screen ready reports true for, and returns it.
func (c *twoPersonaChat) waitScreen(ready func(string) bool) string {
	c.t.Helper()
	timeout := time.After(10 * time.Second)
	last := ""
	for {
		select {
		case view := <-c.views:
			last = view
			if ready(view) {
				return view
			}
		case <-timeout:
			c.t.Fatalf("screen never became ready:\n%s", last)
			return ""
		}
	}
}

// speakerOf names the reply on screen that holds text: the nearest heading
// above it.
func speakerOf(view, text string) string {
	at := strings.Index(view, text)
	if at < 0 {
		return ""
	}
	heading := strings.LastIndex(view[:at], "● ")
	if heading < 0 {
		return ""
	}
	name, _, _ := strings.Cut(view[heading+len("● "):], "\n")
	return strings.TrimSpace(name)
}

// Typing a message to Obey while Anika works leaves her turn running: Obey
// answers while her request is still open, and her reply arrives afterwards
// under her name.
func TestTypedMessageToAnotherPersonaLeavesTheWorkingTurnRunning(t *testing.T) {
	c := newTwoPersonaChat(t)
	c.send("Anika, HOLD and check the build")
	select {
	case <-c.anika.held:
	case <-time.After(10 * time.Second):
		t.Fatal("Anika's turn never started")
	}
	c.send("Hey Obey, what time is it?")
	obey := c.reply("obey")
	if obey.Response != "It is noon." {
		t.Fatalf("Obey replied %q", obey.Response)
	}
	if err := c.anika.holdErr(); err != nil {
		t.Fatalf("Anika's turn was cancelled when the message to Obey was sent: %v", err)
	}
	screen := c.waitScreen(func(view string) bool {
		return strings.Contains(view, "continues as job-1") && strings.Contains(view, "job-1 · Anika · ")
	})
	if speakerOf(screen, "Working on it.") != "Anika" || strings.Contains(screen, "interrupted") {
		t.Fatalf("Anika's moved reply is shown as:\n%s", screen)
	}
	if label, row := strings.Index(screen, "continues as job-1"), strings.Index(screen, "⚙ job-1"); label < 0 || row < 0 || label > row {
		t.Fatalf("the job's row is shown before the reply it continues:\n%s", screen)
	}
	close(c.anika.release)
	select {
	case finished := <-c.jobsFinished:
		if finished.Envelope == nil || finished.Envelope.DisplayName != "Anika" || strings.TrimSpace(finished.Summary) != "Found three files." {
			t.Fatalf("Anika's reply arrived as %+v", finished)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Anika's reply never arrived")
	}
	c.waitView("Anika", "Found three files.")
}

// A message to the persona who is working, even one telling her to stop,
// moves her turn too: she answers it while her moved reply keeps going, and
// what to do about that reply is her model's call.
func TestTypedMessageToTheWorkingPersonaMovesHerTurn(t *testing.T) {
	c := newTwoPersonaChat(t)
	c.send("Anika, HOLD and check the build")
	select {
	case <-c.anika.held:
	case <-time.After(10 * time.Second):
		t.Fatal("Anika's turn never started")
	}
	c.send("Anika, stop that.")
	if reply := c.reply("anika"); reply.Response != "Noted." {
		t.Fatalf("Anika replied %q to the next message", reply.Response)
	}
	if err := c.anika.holdErr(); err != nil {
		t.Fatalf("Anika's moved turn was stopped: %v", err)
	}
	close(c.anika.release)
	select {
	case finished := <-c.jobsFinished:
		if finished.Envelope == nil || finished.Envelope.DisplayName != "Anika" || strings.TrimSpace(finished.Summary) != "Found three files." {
			t.Fatalf("Anika's moved reply arrived as %+v", finished)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Anika's moved reply never arrived")
	}
}

// With workers off, a message typed during a turn stops it, the screen says
// why, and the message is answered.
func TestScreenShowsWhyATurnWasStopped(t *testing.T) {
	c := newTwoPersonaChat(t)
	c.send("Anika, HOLD and check the build")
	select {
	case <-c.anika.held:
	case <-time.After(10 * time.Second):
		t.Fatal("Anika's turn never started")
	}
	c.jobs.SetEnabled(false)
	c.send("Anika, how is it going?")
	c.waitScreen(func(view string) bool {
		return strings.Contains(ansi.Strip(view), "The reply was stopped: background workers are off")
	})
	if reply := c.reply("anika"); reply.Response != "Noted." {
		t.Fatalf("Anika replied %q to the next message", reply.Response)
	}
	if c.anika.holdErr() == nil {
		t.Fatal("the turn that could not move was not stopped")
	}
}

// A message typed during a turn that is then dropped leaves no mark: the
// same words sent later between turns take the phrase path.
func TestDroppedTypedMessageLeavesNoMark(t *testing.T) {
	for name, drop := range map[string]func(*conversationModel){
		"screen recovery": func(m *conversationModel) { m.recoverTurnState() },
		"compact first": func(m *conversationModel) {
			m.pendingCompact = true
			m.handleTextTurnDone(textTurnDoneMsg{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			runner := &typedRunner{typed: map[string]bool{}}
			m := sizedConversation(t, 100, 40)
			m.deps = conversationDeps{runner: runner, ctx: t.Context()}
			m.turnState, m.turnCancel = turnTextRunning, func() {}
			m.beginTextBargeIn("cancel", true)
			drop(&m)
			if _, sent := runner.typed["cancel"]; sent {
				t.Fatal("the dropped message was sent")
			}
			m.turnState = turnIdle
			if cmd := m.submitText("cancel"); cmd != nil {
				cmd()
			}
			if typed, ok := runner.typed["cancel"]; !ok || typed {
				t.Fatalf("the message sent between turns was marked: %v", runner.typed)
			}
		})
	}
}

// moveRunner answers a move with err once released, if it has a release.
type moveRunner struct {
	capturingRunner
	err     error
	release chan struct{}
}

func (r moveRunner) OfferTurnMove(string) error {
	if r.release != nil {
		<-r.release
	}
	return r.err
}

// settle runs the move offer cmd returns and hands its answer to m.
func settle(m *conversationModel, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	if msg, ok := cmd().(moveAnsweredMsg); ok {
		m.handleMoveAnswered(msg)
	}
}

// A turn that cannot move is stopped, and the reason is shown; with no reply
// being written there is nothing to explain; one that moved keeps running.
func TestTurnThatCannotMoveIsStoppedWithItsReason(t *testing.T) {
	for _, tc := range []struct {
		err    error
		notice string
	}{
		{job.ErrDisabled, "The reply was stopped: " + job.ErrDisabled.Error() + "."},
		{pipeline.ErrNoTurnToMove, ""},
		{nil, ""},
	} {
		bus := events.NewBus()
		var notices []string
		events.Subscribe(bus, func(e events.Info) { notices = append(notices, e.Message) })
		m := sizedConversation(t, 100, 40)
		m.deps = conversationDeps{runner: moveRunner{err: tc.err}, ctx: t.Context(), bus: bus}
		stopped := false
		m.turnState, m.turnCancel = turnTextRunning, func() { stopped = true }
		settle(&m, m.beginTextBargeIn("Anika, how is it going?", true))
		if stopped != (tc.err != nil) || m.pendingMoved != (tc.err == nil) {
			t.Fatalf("%v: stopped = %v, moved = %v", tc.err, stopped, m.pendingMoved)
		}
		if want := []string{tc.notice}; tc.notice == "" && len(notices) != 0 || tc.notice != "" && !slices.Equal(notices, want) {
			t.Fatalf("%v: notices %q", tc.err, notices)
		}
	}
}

// Offering the move never holds up the screen: Enter returns at once while
// the turn has yet to answer, and the turn is stopped only by the answer.
// An answer that comes after the turn ended changes nothing.
func TestMoveOfferDoesNotBlockTheScreen(t *testing.T) {
	release := make(chan struct{})
	m := sizedConversation(t, 100, 40)
	m.deps = conversationDeps{runner: moveRunner{err: job.ErrDisabled, release: release}, ctx: t.Context(), bus: events.NewBus()}
	stopped := 0
	m.turnState, m.turnCancel = turnTextRunning, func() { stopped++ }
	returned := make(chan tea.Cmd, 1)
	go func() { returned <- m.beginTextBargeIn("Anika, how is it going?", true) }()
	var cmd tea.Cmd
	select {
	case cmd = <-returned:
	case <-time.After(time.Second):
		t.Fatal("Enter waited for the turn to answer the move")
	}
	if stopped != 0 || cmd == nil {
		t.Fatalf("stopped %d times before the answer", stopped)
	}
	close(release)
	answer := cmd().(moveAnsweredMsg)
	m.handleTextTurnDone(textTurnDoneMsg{})
	m.handleMoveAnswered(answer)
	if stopped != 0 {
		t.Fatal("an answer after the turn ended stopped something")
	}
}

// When the persona named cannot take over, the moved reply's label says it
// was stopped and why, and the job is not shown as one the user killed.
func TestMovedReplyStoppedForAPersonaThatCouldNotTakeOverSaysWhy(t *testing.T) {
	m := sizedConversation(t, 100, 40)
	m.handleEvent(events.JobQueued{ID: "job-1", Task: "check the build", Persona: "Anika"})
	m.handleEvent(events.ResponseReady{Response: "Working on it.", ContinuedAs: "job-1", Envelope: &events.ResponseEnvelope{PersonaID: "anika", DisplayName: "Anika"}})
	m.handleEvent(events.JobAborted{ID: "job-1", Task: "check the build", Reason: events.AbortNotTakenOver})
	view := stripANSI(m.View())
	if strings.Contains(view, "continues as job-1") || strings.Contains(view, "killed") || !strings.Contains(view, "stopped: the persona you named could not take over") {
		t.Fatalf("screen:\n%s", view)
	}
}

// capturingRunner reports captured speech waiting.
type capturingRunner struct{}

func (capturingRunner) RunTurn(context.Context) (string, error)       { return "", nil }
func (capturingRunner) RunTurnTextMode(context.Context, string) error { return nil }
func (capturingRunner) HasCapturedInput() bool                        { return true }

// The typed message that moved a turn is sent next even when speech was
// captured meanwhile; captured speech still goes first after an ordinary stop.
func TestTypedMessageThatMovedATurnRunsBeforeCapturedSpeech(t *testing.T) {
	for _, moved := range []bool{true, false} {
		m := sizedConversation(t, 100, 40)
		m.deps = conversationDeps{runner: capturingRunner{}, ctx: t.Context(), voice: true}
		m.voiceEnabled = true
		m.turnState, m.pendingText, m.pendingMoved = turnVoiceCanceling, "Hey Obey, what time is it?", moved
		m.handleTextTurnDone(textTurnDoneMsg{})
		want := turnVoiceListening
		if moved {
			want = turnTextRunning
		}
		if m.turnState != want {
			t.Fatalf("moved=%v: next turn state %v, want %v", moved, m.turnState, want)
		}
	}
}

// typedRunner records whether each text turn was marked as typed during a
// running turn.
type typedRunner struct {
	capturingRunner
	typed map[string]bool
}

func (r *typedRunner) RunTurnTextMode(ctx context.Context, input string) error {
	r.typed[input] = pipeline.TypedDuringTurn(ctx)
	return nil
}

func (r *typedRunner) HasCapturedInput() bool { return false }

// A message typed while a turn runs reaches the pipeline marked as such, so
// a job phrase in it goes to the model; one typed between turns is not.
func TestMessageTypedDuringATurnIsMarked(t *testing.T) {
	runner := &typedRunner{typed: map[string]bool{}}
	m := sizedConversation(t, 100, 40)
	m.deps = conversationDeps{runner: runner, ctx: t.Context()}
	m.turnState, m.turnCancel = turnTextRunning, func() {}
	m.beginTextBargeIn("cancel", true)
	if cmd := m.handleTextTurnDone(textTurnDoneMsg{}); cmd != nil {
		cmd()
	}
	m.turnState = turnIdle
	if cmd := m.submitText("status"); cmd != nil {
		cmd()
	}
	if typed, ok := runner.typed["cancel"]; !ok || !typed {
		t.Fatalf("the message typed during the turn was not marked: %v", runner.typed)
	}
	if typed, ok := runner.typed["status"]; !ok || typed {
		t.Fatalf("a message typed between turns was marked: %v", runner.typed)
	}
}
