package personaruntime

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/brain"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
)

// groupAfterMove turns group participation on after Anika's turn was moved,
// with a policy that sends every message to the whole group, where everyone
// passes.
func groupAfterMove(t *testing.T) (*movingLocalConversation, *closeWatch, *groupPolicy) {
	t.Helper()
	c, busy := newSamePersonaMove(t)
	c.holdAndMove(followUp)
	policy := &groupPolicy{
		audience: func(_ context.Context, r discussion.AudienceRequest) (discussion.Audience, error) {
			keys := []string{}
			for _, p := range r.Participants {
				keys = append(keys, p.Key)
			}
			return discussion.Audience{Kind: "group", Members: keys, Coverage: "all", Reason: "explicit"}, nil
		},
		next: func(context.Context, discussion.Context) (discussion.Next, error) {
			return discussion.Next{Kind: "yield", Reason: "no_contribution"}, nil
		},
		check: func(context.Context, discussion.Context, discussion.Persona) (discussion.Contribution, error) {
			return discussion.Contribution{Kind: "pass", Reason: "no_contribution"}, nil
		},
	}
	c.selector.opts.Base.GroupParticipationEnabled = true
	c.selector.opts.DiscussionDecider = policy
	return c, busy, policy
}

func holdsLine(turns []brain.Turn, line string) int {
	return countTurns(turns, func(t brain.Turn) bool { return t.Role == "user" && t.Content == line })
}

// A message the group passes on, sent while a moved reply runs, leaves that
// reply running and its provider untouched, and the line is kept.
func TestGroupMessageAfterAMoveLeavesTheMovedReplyRunning(t *testing.T) {
	c, busy, _ := groupAfterMove(t)
	line := "Everyone, thoughts?"
	if err := c.p.RunTurnTextMode(t.Context(), line); err != nil {
		t.Fatal(err)
	}
	c.requireHeldRunning(busy)
	if c.p.Brain == brain.Provider(busy) {
		t.Fatal("the group message was admitted on the moved reply's provider")
	}
	if n := holdsLine(busy.History(), line); n != 0 {
		t.Fatal("the group message was written into the moved reply's provider")
	}
	if n := holdsLine(c.p.Brain.History(), line); n != 1 {
		t.Fatalf("the live provider holds the group message %d times: %+v", n, c.p.Brain.History())
	}
	close(c.release)
	if finished := c.awaitMovedFinished(); !strings.Contains(finished.Summary, ollamaReleased) {
		t.Fatalf("job finished = %+v", finished)
	}
	c.say("Go on.")
	for name, turns := range map[string][]brain.Turn{"transcript": c.selector.Transcript(), "saved": c.saved().Turns} {
		if n := holdsLine(turns, line); n != 1 {
			t.Fatalf("%s holds the group message %d times: %+v", name, n, turns)
		}
	}
	requireMovedReplyOnce(t, c)
}

// A moved reply that ends while the group's audience is being decided does
// not make that decision stale.
func TestMovedReplyEndingWhileTheGroupDecidesIsNotStale(t *testing.T) {
	c, _, policy := groupAfterMove(t)
	audience := policy.audience
	var once sync.Once
	policy.audience = func(ctx context.Context, r discussion.AudienceRequest) (discussion.Audience, error) {
		once.Do(func() {
			close(c.release)
			c.awaitMovedFinished()
		})
		return audience(ctx, r)
	}
	line := "Everyone, thoughts?"
	if err := c.p.RunTurnTextMode(t.Context(), line); err != nil {
		t.Fatal(err)
	}
	c.say("Go on.")
	if n := holdsLine(c.selector.Transcript(), line); n != 1 {
		t.Fatalf("the transcript holds the group message %d times", n)
	}
	requireMovedReplyOnce(t, c)
}

// A message the group cannot place asks for names, and still leaves the
// moved reply running and its provider untouched.
func TestUnclearGroupMessageAfterAMoveLeavesTheMovedReplyRunning(t *testing.T) {
	c, busy, policy := groupAfterMove(t)
	policy.audience = func(context.Context, discussion.AudienceRequest) (discussion.Audience, error) {
		return discussion.Audience{Kind: "clarify", Reason: "ambiguous", Unresolved: []string{"them"}}, nil
	}
	line := "Ask them."
	if err := c.p.RunTurnTextMode(t.Context(), line); err == nil {
		t.Fatal("an unclear group message was answered")
	}
	c.requireHeldRunning(busy)
	if n := holdsLine(busy.History(), line); n != 0 {
		t.Fatal("the message was written into the moved reply's provider")
	}
	close(c.release)
	c.awaitMovedFinished()
}
