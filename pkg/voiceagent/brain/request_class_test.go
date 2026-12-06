package brain

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/job"
)

// A request marked background after it started gives the model's slot to a
// live request as a job's does, and is sent again.
func TestRequestMarkedBackgroundGivesWayToALiveRequest(t *testing.T) {
	s := newSlotServer(t, 1)
	ctx, class := WithRequestClass(t.Context())
	class.MarkBackground()
	done := make(chan sent, 1)
	go func() {
		answer, err := s.send(ctx, "fixture", "work")
		done <- sent{answer, err}
	}()
	<-s.working
	if answer, err := s.send(t.Context(), "fixture", "hello"); err != nil || answer != "reply" {
		t.Fatalf("live answer %q, %v", answer, err)
	}
	<-s.working
	close(s.finish)
	if got := <-done; got.err != nil || got.answer != "result" {
		t.Fatalf("marked request answer %q, %v", got.answer, got.err)
	}
	arrivals, cancelled := s.seen()
	if want := "fixture:work,fixture:hello,fixture:work"; strings.Join(arrivals, ",") != want || cancelled != 1 {
		t.Fatalf("arrivals %v, cancelled %d; want %s, 1", arrivals, cancelled, want)
	}
}

// An unmarked request is live: it never waits for a slot.
func TestUnmarkedRequestIsLive(t *testing.T) {
	s := newSlotServer(t, 1)
	release, err := gateFor(s.o.slotKey("fixture")).acquireLive(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, class := WithRequestClass(t.Context())
	class.OnSlotWait(func(bool) { t.Error("a live request waited for a slot") })
	if BackgroundRequest(ctx) {
		t.Fatal("an unmarked request reads as background")
	}
	if answer, err := s.send(ctx, "fixture", "hello"); err != nil || answer != "reply" {
		t.Fatalf("answer %q, %v", answer, err)
	}
}

// A marked request's wait for a slot is reported while it lasts, including
// to a hook set after the wait began.
func TestSlotWaitIsReported(t *testing.T) {
	s := newSlotServer(t, 1)
	release, err := gateFor(s.o.slotKey("fixture")).acquireLive(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	ctx, class := WithRequestClass(t.Context())
	class.MarkBackground()
	done := make(chan error, 1)
	go func() {
		_, err := s.send(ctx, "fixture", "hello")
		done <- err
	}()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		class.mu.Lock()
		waiting := class.waiting
		class.mu.Unlock()
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the marked request never waited")
		}
	}
	reports := make(chan bool, 2)
	class.OnSlotWait(func(waiting bool) { reports <- waiting })
	if got := <-reports; !got {
		t.Fatal("a wait under way was not reported")
	}
	release()
	if got := <-reports; got {
		t.Fatal("the end of the wait was not reported")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestJobRequestReadsAsBackground(t *testing.T) {
	if BackgroundRequest(context.Background()) || !BackgroundRequest(job.WithID(context.Background(), "job-1")) {
		t.Fatal("a request reads as background without a job, or as live with one")
	}
}
