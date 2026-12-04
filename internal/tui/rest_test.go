package tui

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/namegate"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/pipeline"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/summon"
)

// scriptedRest is a sleep that ends the way a test says.
type scriptedRest struct {
	// idles is how many times idle is called while asleep, after the call
	// on the way in.
	idles int
	// named is whether the name is then heard. If not, the sleep goes on
	// until the context ends.
	named bool
	// nobody is whether the listening that follows ends with nobody having
	// spoken to the assistant.
	nobody bool
	rests  atomic.Int32
}

func (r *scriptedRest) Rest(ctx context.Context, idle func()) (context.Context, func() bool, bool) {
	r.rests.Add(1)
	idle()
	for i := 0; i < r.idles; i++ {
		idle()
	}
	if ctx.Err() != nil {
		return nil, nil, false
	}
	if !r.named {
		<-ctx.Done()
		return nil, nil, false
	}
	listen, cancel := context.WithCancel(ctx)
	if r.nobody {
		cancel()
	}
	return listen, func() bool { cancel(); return r.nobody }, true
}

func notSpeaking() bool { return false }

func heardSaying(text string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		if ctx.Err() != nil {
			return "half heard", ctx.Err()
		}
		return text, nil
	}
}

func TestARestedTurnListensOnceNamed(t *testing.T) {
	text, err, yielded := restedTurn(context.Background(), &scriptedRest{named: true}, func() bool { return false }, notSpeaking, heardSaying("nora, what time is it"))
	if text != "nora, what time is it" || err != nil || yielded {
		t.Fatalf("turn = %q, %v, yielded %v", text, err, yielded)
	}
}

// Listening that ends with nobody speaking to the assistant is not a failed
// turn, and what was half heard is dropped.
func TestARestedTurnThatNobodySpokeInIsSilence(t *testing.T) {
	text, err, yielded := restedTurn(context.Background(), &scriptedRest{named: true, nobody: true}, func() bool { return false }, notSpeaking, heardSaying("unused"))
	if text != "" || err != nil || !yielded {
		t.Fatalf("turn = %q, %v, yielded %v", text, err, yielded)
	}
}

// Asleep, no recogniser is running for finished work to interrupt. The
// sleep itself gives way, without recognising anything.
func TestSleepGivesWayToFinishedWork(t *testing.T) {
	ran := false
	run := func(context.Context) (string, error) { ran = true; return "", nil }
	_, err, yielded := restedTurn(context.Background(), &scriptedRest{idles: 1}, func() bool { return true }, notSpeaking, run)
	if err != nil || !yielded || ran {
		t.Fatalf("err %v, yielded %v, recognised %v", err, yielded, ran)
	}
}

// On the way in the driver has just chosen this turn over what is waiting;
// giving way there would go round at once.
func TestSleepDoesNotGiveWayOnTheWayIn(t *testing.T) {
	text, err, yielded := restedTurn(context.Background(), &scriptedRest{named: true}, func() bool { return true }, notSpeaking, heardSaying("nora"))
	if text != "nora" || err != nil || yielded {
		t.Fatalf("turn = %q, %v, yielded %v", text, err, yielded)
	}
}

// Typing while she is asleep cancels the turn, as it cancels one that is
// listening: that is a cancelled turn and not silence.
func TestACancelledSleepIsACancelledTurn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	_, err, yielded := restedTurn(ctx, &scriptedRest{}, func() bool { return false }, notSpeaking, heardSaying("unused"))
	if !errors.Is(err, context.Canceled) || yielded {
		t.Fatalf("err %v, yielded %v", err, yielded)
	}
}

// The driver sleeps before a voice turn, treats a sleep that gave way as
// silence, and starts the next turn, which sleeps again.
func TestTheDriverSleepsBetweenVoiceTurns(t *testing.T) {
	rest := &scriptedRest{named: true, nobody: true}
	m := conversationModel{
		deps:         conversationDeps{runner: &fakeTurnRunner{}, ctx: context.Background(), voice: true},
		voiceEnabled: true, rest: rest,
	}
	cmd := m.resumeListening()
	if cmd == nil || m.turnState != turnVoiceListening {
		t.Fatal("no voice turn started")
	}
	done, ok := cmd().(voiceTurnDoneMsg)
	if !ok || done.text != "" || done.err != nil || rest.rests.Load() != 1 {
		t.Fatalf("turn ended %+v after %d rests", done, rest.rests.Load())
	}
	if next := m.handleVoiceTurnDone(done); next == nil || m.turnState != turnVoiceListening || m.voiceFailures != 0 {
		t.Fatalf("after a sleep that gave way: state %v, failures %d", m.turnState, m.voiceFailures)
	}
}

// Pressing the talk key is addressing her: its turn does not wait to be named.
func TestTheTalkKeyDoesNotWaitToBeNamed(t *testing.T) {
	rest := &scriptedRest{}
	m := conversationModel{
		deps:         conversationDeps{runner: &fakeTurnRunner{}, ctx: context.Background(), voice: true},
		voiceEnabled: true, rest: rest, talkKeyTurn: new(atomic.Bool),
	}
	m.keyOwnsTurn(true)
	if _, ok := m.dispatchVoiceTurn()().(voiceTurnDoneMsg); !ok || rest.rests.Load() != 0 {
		t.Fatalf("the talk key's turn rested %d times", rest.rests.Load())
	}
}

type restMicrophone struct{ pipeline.CaptureMonitor }

func (restMicrophone) Start(context.Context) error { return nil }
func (restMicrophone) Stop()                       {}
func (restMicrophone) Reset()                      {}

// Only an agent sleeps. The chat in a terminal of its own was opened to be
// talked to, and recognises everything as it always has.
func TestOnlyAnAgentSleeps(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	config.SetProductForTest(t, config.Product{Name: "Nora", Slug: "nora", Command: "nora", StayAwake: time.Minute})
	listening := 0
	previous := listenForNames
	listenForNames = func(*pipeline.Pipeline, *events.Bus, *config.Config, []string, func(error)) (func(), error) {
		listening++
		return func() { listening-- }, nil
	}
	t.Cleanup(func() { listenForNames = previous })

	for _, agent := range []bool{false, true} {
		cfg := &config.Config{NameSummonEnabled: true, AcousticNameEnabled: true}
		app := NewApp(cfg)
		if agent {
			app.leave = func() tea.Msg { return nil }
		}
		app.conversation.agentName = "Nora"
		gate, err := namegate.New("Nora", cfg)
		if err != nil {
			t.Fatal(err)
		}
		app.conversation.nameSummon = &summonGate{gate: gate, keyTurn: new(atomic.Bool)}
		rt := fakeRuntime()
		rt.Voice, rt.SessionCfg = true, cfg
		rt.Pipeline.Capture = restMicrophone{}
		app.installRest(rt)
		if sleeps := app.conversation.rest != nil; sleeps != agent || (listening == 1) != agent {
			t.Fatalf("agent %v: sleeps %v, keyword listeners %d", agent, sleeps, listening)
		}
		if rt.Cleanup != nil {
			rt.Cleanup()
		}
		if listening != 0 {
			t.Fatalf("agent %v: the keyword listener outlived its conversation", agent)
		}
	}
}

// Falling asleep and waking reach the chat's screen.
func TestTheChatShowsAsleep(t *testing.T) {
	m := sizedConversation(t, 100, 30)
	m.voiceEnabled, m.deps.voice, m.deps.runner = true, true, &fakeTurnRunner{}
	m.handleEvent(events.Resting{Asleep: true})
	if !m.asleep || !strings.Contains(stripANSI(m.View()), "asleep") {
		t.Fatal("asleep is not shown")
	}
	m.handleEvent(events.Resting{Asleep: false})
	if m.asleep || strings.Contains(stripANSI(m.View()), "asleep") {
		t.Fatal("awake is still shown as asleep")
	}
}

// Told goodbye, a terminal chat ends. An agent's window closes and it goes
// on listening: an assistant there all day must not be left deaf.
func TestGoodbyeLeavesAnAgentListening(t *testing.T) {
	for _, agent := range []bool{false, true} {
		m := conversationModel{
			deps:         conversationDeps{runner: &fakeTurnRunner{}, ctx: context.Background(), voice: true},
			voiceEnabled: true, staysUp: agent,
		}
		cmd := m.handleVoiceTurnDone(voiceTurnDoneMsg{text: "Goodbye."})
		if cmd == nil {
			t.Fatalf("agent %v: goodbye did nothing", agent)
		}
		if listening := m.turnState == turnVoiceListening; listening != agent || m.quitting == agent {
			t.Fatalf("agent %v: listening %v, quitting %v", agent, listening, m.quitting)
		}
	}
}

// A voice turn that ends cancelled is the end of a terminal chat. An agent
// listens again, after a pause.
func TestACancelledTurnDoesNotEndAnAgent(t *testing.T) {
	m := conversationModel{
		deps:         conversationDeps{runner: &fakeTurnRunner{}, ctx: context.Background(), voice: true},
		voiceEnabled: true, staysUp: true,
	}
	if cmd := m.handleVoiceTurnDone(voiceTurnDoneMsg{err: context.Canceled}); cmd == nil || m.quitting {
		t.Fatalf("quitting %v", m.quitting)
	}
}

// A finished job's result is spoken by the pipeline itself when no turn is
// in flight, and a voice turn stops whatever is playing as it begins. So
// while the result is being said the sleep does not give way to report it,
// and listening does not start: the result was cut off after a second.
func TestAResultBeingSpokenIsLetFinish(t *testing.T) {
	var saying atomic.Bool
	saying.Store(true)
	ran := false
	run := func(context.Context) (string, error) { ran = true; return "", nil }
	// Work is waiting to be reported, but it is the thing being said.
	rest := &scriptedRest{idles: 3, named: true}
	started := make(chan struct{})
	done := make(chan bool, 1)
	go func() {
		close(started)
		_, _, yielded := restedTurn(context.Background(), rest, func() bool { return true }, saying.Load, run)
		done <- yielded
	}()
	<-started
	select {
	case <-done:
		t.Fatal("the turn went on while the result was being said")
	case <-time.After(4 * spokenResultPoll):
	}
	if ran {
		t.Fatal("listening started over the result")
	}
	saying.Store(false)
	select {
	case yielded := <-done:
		if yielded || !ran {
			t.Fatalf("after the result: yielded %v, listened %v", yielded, ran)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the turn never went on after the result was said")
	}
}

// Asleep and awake reach the screen through the bridge, and are not dropped
// when it is busy.
func TestRestingIsCarriedToTheScreen(t *testing.T) {
	bus, bridge := events.NewBus(), newEventBridge(4)
	bridge.attach(bus)
	bus.Emit(events.Resting{Asleep: true})
	msg, ok := bridge.wait()().(busEventMsg)
	if resting, is := msg.event.(events.Resting); !ok || !is || !resting.Asleep || !isDurableBridgeMsg(msg) {
		t.Fatalf("carried %+v", msg)
	}
}

// Summoned by name, the name comes first: "Nora, start over" is still the
// command, and something that merely mentions starting over is not.
func TestASpokenCommandMayOpenWithTheName(t *testing.T) {
	gate, err := summon.NewGate("Nora", nil)
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]bool{
		"Nora, start over.":          true,
		"Hey Nora, new conversation": true,
		"Start over.":                true,
		"Nora, should I start over?": false,
		"Tell Nora to start over":    false,
	} {
		cleared := false
		m := conversationModel{
			deps: conversationDeps{runner: &fakeTurnRunner{}, ctx: context.Background(), voice: true,
				clearHistory: func() { cleared = true }},
			voiceEnabled: true, staysUp: true,
			nameSummon: &summonGate{gate: gate},
		}
		m.handleVoiceTurnDone(voiceTurnDoneMsg{text: text})
		if cleared != want {
			t.Errorf("%q: cleared %v, want %v", text, cleared, want)
		}
	}
	// The name in front of a word that ends a chat is a request to her.
	m := conversationModel{
		deps:         conversationDeps{runner: &fakeTurnRunner{}, ctx: context.Background(), voice: true},
		voiceEnabled: true, nameSummon: &summonGate{gate: gate},
	}
	if m.handleVoiceTurnDone(voiceTurnDoneMsg{text: "Nora, stop."}); m.quitting {
		t.Error(`"Nora, stop" ended the chat`)
	}
}
