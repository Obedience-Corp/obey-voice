package pipeline

import (
	"testing"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/job"
)

func TestStopsAllHearsEveryJobOnly(t *testing.T) {
	names := []string{"robin", "Robin"}
	for _, said := range []string{
		"Kill all of them.",
		"Stop all the jobs.",
		"Cancel everything",
		"stop them all",
		"Stop all of them!",
		"Okay, just cancel all of your jobs please.",
		"Robin, stop every task.",
		"Stop all the background jobs now",
		"No. Kill all of them.",
	} {
		if !stopsAll(said, names) {
			t.Errorf("%q not heard as stop all", said)
		}
	}
	for _, said := range []string{
		"Stop the one about all the invoices.",
		"Stop all the invoices.",
		"Stop spinning up new jobs.",
		"Don't stop all of them.",
		"How do I stop all of them?",
		"Stop.",
		"Kill them.",
		"Cancel the summary.",
		"Is everything done?",
		"Stop everything about the notes.",
	} {
		if stopsAll(said, names) {
			t.Errorf("%q heard as stop all", said)
		}
	}
}

// "Kill all of them" ends every running and queued job the persona started,
// whatever job_control call the model made for it, and leaves other
// personas' jobs alone.
func TestPersonaStopAllCancelsEveryOwnJob(t *testing.T) {
	for name, round := range map[string]func(ids []string) []api.ChatResponse{
		"one job named": func(ids []string) []api.ChatResponse { return batch(controlCall("cancel", ids[0])) },
		"missing id":    func([]string) []api.ChatResponse { return batch(toolCall("job_control", "action", "cancel")) },
		"several calls": func(ids []string) []api.ChatResponse {
			return batch(controlCall("cancel", ids[0]), controlCall("cancel", ids[1]))
		},
		"unlisted id": func([]string) []api.ChatResponse { return batch(controlCall("cancel", "all")) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newPersonaControlHarness(t)
			running := h.spawn("Summarize the quarterly notes")
			other := h.spawnAs("sage", "Render the demo video")
			queued := []string{h.spawn("Download the release archive"), h.spawn("Tidy the fixture folder")}
			ids := append([]string{running}, queued...)
			r := h.turn(true, "Kill all of them.", replies(round(ids)))
			r.settled(t, 1, "", "Stopped all 3 of my jobs.")
			if receipt := r.ranWork(t, WorkCancel); len(receipt.Jobs) != 3 {
				t.Fatalf("receipt = %+v", receipt)
			}
			for _, id := range ids {
				if h.state(id) != job.StateAborted {
					t.Fatalf("job %s is %s", id, h.state(id))
				}
			}
			if h.state(other) == job.StateAborted {
				t.Fatal("another persona's job was cancelled")
			}
		})
	}
}

func TestPersonaStopAllLeavesOtherControlsAlone(t *testing.T) {
	h := newPersonaControlHarness(t)
	running := h.spawn("Summarize the quarterly notes")
	queued := h.spawn("Download the release archive")

	r := h.turn(true, "Stop the one about all the invoices.", replies(batch(toolCall("job_control", "action", "cancel"))))
	r.refused(t, "no_job")
	if len(r.spoken) != 1 || r.spoken[0] != "Which job do you mean: Summarize the quarterly notes; or Download the release archive?" {
		t.Fatalf("spoken = %q", r.spoken)
	}

	r = h.turn(true, "Stop all of them.", replies(batch(controlCall("report", running))))
	r.ranWork(t, WorkReport)
	if h.state(running) != job.StateRunning || h.state(queued) != job.StateQueued {
		t.Fatalf("states after a report: %s %s", h.state(running), h.state(queued))
	}
}

func TestPersonaStopAllWithNoJobsOfItsOwn(t *testing.T) {
	h := newPersonaControlHarness(t)
	other := h.spawnAs("sage", "Render the demo video")
	r := h.turn(true, "Kill all of them.", replies(batch(toolCall("job_control", "action", "cancel"))))
	r.settled(t, 1, "", nothingRunningLine)
	r.refused(t, refusedNoJobs)
	if h.state(other) == job.StateAborted {
		t.Fatal("another persona's job was cancelled")
	}
}
