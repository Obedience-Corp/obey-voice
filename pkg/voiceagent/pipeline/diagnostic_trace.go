package pipeline

import (
	"encoding/json"
	"log"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// Trace low-rate lifecycle metadata to the host's existing diagnostic sink.
// The TUI redirects stderr to native-diagnostics.log even when experimental
// work journaling is disabled. Do not serialize event structs wholesale: they
// can contain transcripts, prompts, tool output and credentials.
func tracePipelineEvent(event events.Event) {
	record := pipelineTraceRecord(event)
	if record == nil {
		return
	}
	data, err := json.Marshal(record)
	if err == nil {
		log.Printf("obey-voice: turn_trace %s", data)
	}
}

func pipelineTraceRecord(event events.Event) map[string]any {
	// Skip high-rate callbacks and token deltas before allocating a record.
	switch event.(type) {
	case events.STTPhase, events.UserInput, events.ThinkingStarted, events.ThinkingComplete,
		events.SpeakingStarted, events.SpeakingComplete, events.SpeakingInterrupted,
		events.TurnInterrupted, events.ResponseReady, events.TurnMetrics, events.RouteDecided, events.Error:
	default:
		return nil
	}
	r := map[string]any{"event": events.EventType(event)}
	switch e := event.(type) {
	case events.STTPhase:
		r["phase"], r["elapsed_ms"] = e.Phase, e.Elapsed.Milliseconds()
	case events.UserInput:
		r["input_bytes"] = len(e.Text)
	case events.ThinkingStarted:
	case events.ThinkingComplete:
		r["elapsed_ms"] = e.Elapsed.Milliseconds()
	case events.SpeakingStarted:
		r["sink"], r["elapsed_ms"] = e.AudibleSink, e.Elapsed.Milliseconds()
	case events.SpeakingComplete:
		r["sink"], r["interrupted"] = e.AudibleSink, e.Interrupted
		r["elapsed_ms"] = e.Elapsed.Milliseconds()
	case events.SpeakingInterrupted:
		r["reason"] = e.Reason
		r["since_playback_ms"] = e.SincePlaybackStart.Milliseconds()
		r["stop_latency_ms"] = e.DetectionToPlaybackStop.Milliseconds()
	case events.TurnInterrupted:
		r["reason"] = e.Reason
	case events.ResponseReady:
		r["interrupted"] = e.Interrupted
		if e.ContinuedAs != "" {
			r["continued_as"] = e.ContinuedAs
		}
	case events.TurnMetrics:
		r["outcome"], r["interrupted"], r["degraded"] = e.Outcome, e.Interrupted, e.Degraded
		r["sink"], r["tts_provider"] = e.AudibleSink, e.TTSProvider
		r["timing"], r["stall_watchdog"], r["underruns"] = e.Timing, e.StallWatchdogFired, e.Underruns
		if e.SpeechStop != nil {
			r["speech_stop"] = e.SpeechStop
		}
		if e.Route != nil {
			r["route"] = e.Route
		}
	case events.RouteDecided:
		// Task and Message hold what was said; they stay out of the log.
		r["kind"], r["state"] = e.Kind, e.State
		for key, value := range map[string]string{"tier": e.Tier, "reason_code": e.ReasonCode, "action": e.Action, "source": e.Source, "job_id": e.JobID, "response_id": e.ResponseID} {
			if value != "" {
				r[key] = value
			}
		}
	case events.Error:
		r["stage"] = e.Stage
	default:
		return nil
	}
	if id := events.ResponseIdentity(event); id != nil {
		r["session_id"], r["response_id"] = id.SessionID, id.ResponseID
		r["persona_id"] = id.PersonaID
	}
	return r
}

var jobBoundaryEvents = map[string]string{"queued": "job_queued", "started": "job_started", "done": "job_finished", "failed": "job_failed", "aborted": "job_aborted"}

// traceJob writes a job boundary to the diagnostic log. parent is the
// response of the turn that started the job and result the response its
// report is saved under, so a saved turn can be matched to its job.
func traceJob(id, state, parent string, result events.ResponseEnvelope, elapsed time.Duration) {
	name := jobBoundaryEvents[state]
	if name == "" {
		return
	}
	r := map[string]any{"event": name, "job_id": id}
	for key, value := range map[string]string{"parent_response_id": parent, "result_response_id": result.ResponseID, "session_id": result.SessionID, "persona_id": result.PersonaID} {
		if value != "" {
			r[key] = value
		}
	}
	if elapsed > 0 {
		r["elapsed_ms"] = elapsed.Milliseconds()
	}
	if data, err := json.Marshal(r); err == nil {
		log.Printf("obey-voice: turn_trace %s", data)
	}
}
