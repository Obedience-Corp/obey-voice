package personaruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

const followUp = "What is the vault code?"

// newSamePersonaMove is a conversation with Anika answering, whose turns any
// typed line moves.
func newSamePersonaMove(t *testing.T) (*movingLocalConversation, *closeWatch) {
	t.Helper()
	c := newMovingLocalConversation(t)
	c.p.NamesOtherPersona = func(string) bool { return true }
	c.say("Note that the vault code is cobalt.", "switch to Anika")
	return c, c.live()
}

// requireHeldRunning fails when the moved request was stopped or its
// provider closed.
func (c *movingLocalConversation) requireHeldRunning(busy *closeWatch) {
	c.t.Helper()
	select {
	case <-c.heldStopped:
		c.t.Fatal("the moved request was stopped")
	default:
	}
	if busy.isClosed() {
		c.t.Fatal("the moved request's provider was closed while it ran")
	}
}

func (c *movingLocalConversation) awaitMovedFinished() events.JobFinished {
	c.t.Helper()
	select {
	case finished := <-c.finished:
		return finished
	case <-time.After(10 * time.Second):
		c.t.Fatal("the moved request never finished")
		return events.JobFinished{}
	}
}

// requireFollowUpSent checks the request the follow-up was sent: Anika's
// held line with the part of her reply kept at the move, without the tool
// round her moved request ran, and the follow-up last.
func requireFollowUpSent(t *testing.T, body []byte) {
	t.Helper()
	messages := conversationMessages(t, body)
	held := -1
	for i, m := range messages {
		if m.Role == "user" && lastUserLine([]struct{ Role, Content string }{{m.Role, m.Content}}) == anikaHeldLine {
			held = i
		}
	}
	if held < 0 || held+1 >= len(messages) || messages[held+1] != (chatMessage{"assistant", "I read the notes."}) {
		t.Fatalf("the moved line and its kept reply were not sent: %+v", messages)
	}
	if last := messages[len(messages)-1]; last.Role != "user" || lastUserLine([]struct{ Role, Content string }{last}) != followUp {
		t.Fatalf("the follow-up is not the last message: %+v", messages)
	}
	if strings.Contains(string(body), "notes.txt") {
		t.Fatalf("the moved request's tool round was sent with the follow-up: %s", body)
	}
}

// A follow-up to the persona whose turn was moved runs on a fresh provider
// given the conversation up to the move. The moved request keeps running on
// its own provider, which is closed once it ends, and its reply is recorded
// once.
func TestFollowUpToTheMovedPersonaRunsOnAFreshProvider(t *testing.T) {
	c, busy := newSamePersonaMove(t)
	c.holdAndMove(followUp)
	c.say(followUp)

	if c.p.Brain == brain.Provider(busy) || c.selector.Snapshot().PersonaID != "anika" {
		t.Fatalf("the follow-up did not get a fresh provider for Anika: %+v", c.selector.Snapshot())
	}
	c.requireHeldRunning(busy)
	sent := c.requests()
	requireFollowUpSent(t, sent[len(sent)-1])

	close(c.release)
	if finished := c.awaitMovedFinished(); finished.Envelope == nil || finished.Envelope.PersonaID != "anika" || finished.Summary != " Let me think "+ollamaReleased {
		t.Fatalf("job finished = %+v", finished)
	}
	select {
	case <-busy.closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the moved request's provider was not closed after it ended")
	}
	c.say("Go on.")
	requireMovedReplyOnce(t, c)
}

func requireMovedReplyOnce(t *testing.T, c *movingLocalConversation) {
	t.Helper()
	for name, turns := range map[string][]brain.Turn{"transcript": c.selector.Transcript(), "saved": c.saved().Turns} {
		replies := countTurns(turns, func(t brain.Turn) bool {
			return t.Role == "assistant" && t.PersonaID == "anika" && strings.Contains(t.Content, ollamaReleased)
		})
		lines := countTurns(turns, func(t brain.Turn) bool { return t.Role == "user" && strings.Contains(t.Content, ollamaRelease) })
		if replies != 1 || lines != 1 {
			t.Fatalf("%s holds %d replies and %d lines of the moved request: %+v", name, replies, lines, turns)
		}
	}
}

// A provider that cannot be built for the follow-up fails that turn only:
// the moved request keeps running, and the next message gets the fresh
// provider.
func TestFailedRebuildLeavesTheMovedRequestRunning(t *testing.T) {
	c, busy := newSamePersonaMove(t)
	c.holdAndMove(followUp)
	build := c.selector.opts.NewBrain
	c.selector.opts.NewBrain = func(context.Context, *config.Config) (brain.Provider, error) {
		return nil, errors.New("model server unreachable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := c.p.RunTurnTextMode(ctx, followUp); err == nil {
		t.Fatal("the follow-up ran without a provider for it")
	}
	if c.p.Brain != brain.Provider(busy) {
		t.Fatal("a failed rebuild replaced the live provider")
	}
	c.requireHeldRunning(busy)

	c.selector.opts.NewBrain = build
	c.say(followUp)
	if c.p.Brain == brain.Provider(busy) {
		t.Fatal("the next message did not get a fresh provider")
	}
	c.requireHeldRunning(busy)
	close(c.release)
	c.awaitMovedFinished()
	c.say("Go on.")
	requireMovedReplyOnce(t, c)
}

// A profile edit that cannot be read while the moved request runs keeps the
// last good binding, on a fresh provider.
func TestMalformedProfileStillRebuildsTheBusyProvider(t *testing.T) {
	c, busy := newSamePersonaMove(t)
	c.holdAndMove(followUp)
	if err := os.WriteFile(filepath.Join(c.catalog.Dir, "anika", "persona.yaml"), []byte("schema: [broken\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.say(followUp)
	if c.p.Brain == brain.Provider(busy) || c.selector.Snapshot().PersonaID != "anika" {
		t.Fatalf("the follow-up did not get a fresh provider for Anika: %+v", c.selector.Snapshot())
	}
	c.requireHeldRunning(busy)
	close(c.release)
	c.awaitMovedFinished()
}

// A moved request that ended before the next message leaves its reply
// recorded once, and that message runs on a fresh provider.
func TestMovedRequestFinishedBeforeTheFollowUpIsRecordedOnce(t *testing.T) {
	c, busy := newSamePersonaMove(t)
	c.holdAndMove(followUp)
	close(c.release)
	c.awaitMovedFinished()
	c.say(followUp)
	if c.p.Brain == brain.Provider(busy) {
		t.Fatal("the follow-up ran on the moved request's provider")
	}
	c.say("Go on.")
	requireMovedReplyOnce(t, c)
}
