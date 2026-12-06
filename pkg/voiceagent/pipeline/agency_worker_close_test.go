package pipeline

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/job"
)

type closingWorker struct {
	fakeBrain
	closed atomic.Int32
}

func (w *closingWorker) Close() error { w.closed.Add(1); return nil }

func waitClosed(t *testing.T, w *closingWorker) {
	t.Helper()
	for start := time.Now(); w.closed.Load() == 0; time.Sleep(time.Millisecond) {
		if time.Since(start) > 5*time.Second {
			t.Fatal("the replaced worker was never closed")
		}
	}
}

// A replaced worker is closed once, after the jobs that may use it end.
func TestReplacedWorkerIsClosedOnceJobsEnd(t *testing.T) {
	p := &Pipeline{Brain: &fakeBrain{}, Events: events.NewBus()}
	jobs := job.NewTable(t.Context())
	t.Cleanup(jobs.Close)
	first, second := &closingWorker{}, &closingWorker{}
	a := NewAgency(p, jobs, first, &config.Config{}, nil)
	a.Wire()

	release := make(chan struct{})
	if _, err := jobs.Start(t.Context(), job.Spec{Task: "work", Run: func(context.Context) (string, error) {
		<-release
		return "done", nil
	}}); err != nil {
		t.Fatal(err)
	}
	a.ReplaceWorker(second, &config.Config{}, nil)
	time.Sleep(20 * time.Millisecond)
	if first.closed.Load() != 0 {
		t.Fatal("the worker was closed while a job that may use it ran")
	}
	close(release)
	waitClosed(t, first)

	a.ReplaceWorker(second, &config.Config{}, nil)
	third := &closingWorker{}
	a.ReplaceWorker(third, &config.Config{}, nil)
	waitClosed(t, second)
	time.Sleep(20 * time.Millisecond)
	if first.closed.Load() != 1 || third.closed.Load() != 0 {
		t.Fatalf("closed: first %d, third %d", first.closed.Load(), third.closed.Load())
	}
}
