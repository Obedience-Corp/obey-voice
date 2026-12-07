package pipeline

import "testing"

type steerableBrain struct{ *workingBrain }

func (steerableBrain) ReadsWorkerControl() bool { return true }

func TestMovedReplyTakesACorrectionAndAReport(t *testing.T) {
	c := newMovingConversation(t)
	c.p.Brain = steerableBrain{c.anika}
	c.holdTurn()
	c.move()
	id := c.movedJob().ID

	if got := c.p.TellWork(id, "use the other file"); len(got.Jobs) != 1 || got.Jobs[0].Outcome != ControlAccepted {
		t.Fatalf("correction: %+v", got)
	}
	c.anika.mu.Lock()
	control := c.anika.opts[0].ReplyControl
	c.anika.mu.Unlock()
	if control == nil || !control.Waiting() {
		t.Fatal("the correction did not reach the running reply")
	}
	got := c.p.Agency.reportOne(id)
	if got.Outcome != ControlAccepted {
		t.Fatalf("report: %+v", got)
	}
}

func TestMovedReplyWithNoControlStillRefusesACorrection(t *testing.T) {
	c := newMovingConversation(t)
	c.holdTurn()
	c.move()

	got := c.p.TellWork(c.movedJob().ID, "use the other file")
	if len(got.Jobs) != 1 || got.Jobs[0].Reason != steerMoved {
		t.Fatalf("correction: %+v", got)
	}
}
