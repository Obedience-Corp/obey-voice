package pipeline

import (
	"encoding/json"
	"log"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// Copied at qualification, so the trace describes the decision that actually
// stopped playback, rather than a later speaker verdict or audio callback.
type interruptDiagnostic struct {
	SpeakerGate      string `json:"speaker_gate"`
	DuringArm        bool   `json:"during_arm"`
	NeuralChunks     int    `json:"neural_chunks"`
	Audible          bool   `json:"audible"`
	StartupQualified bool   `json:"startup_qualified"`
	NearEndDuringArm bool   `json:"near_end_during_arm"`
	Playing          bool   `json:"playing"`
	// KeptMS is how much capture the next listen starts from; set at the
	// interruption, after qualification. Zero when nothing was trimmed.
	KeptMS int64 `json:"kept_ms"`
	// VerdictWindowMS is where the speaker verdict's analysis window began,
	// in ms after the reply's playback started (negative: before it). Only
	// set when a verdict was consulted (enrolled_only).
	VerdictWindowMS *int64 `json:"verdict_window_after_playback_ms,omitempty"`
}

// Enrolled-only requires a fresh positive match from a window that began after
// the reply started playing: an earlier window heard the user's last question,
// not the sound that tripped the detector. Missing recognition must not admit
// playback echo as a human interruption. A nil source is anyone mode. The
// returned offset is the verdict window's start relative to playback start.
func (c *interruptController) speakerDecision() (bool, string, *int64) {
	if c.speakerVerdict == nil {
		return true, "not_configured", nil
	}
	v := c.speakerVerdict()
	if !v.Healthy {
		return false, "unhealthy", nil
	}
	if !v.HasVerdict {
		return false, "no_verdict", nil
	}
	if v.At.IsZero() || (c.verdictMaxAge > 0 && time.Since(v.At) > c.verdictMaxAge) {
		return false, "stale", nil
	}
	started := c.playbackStart.Load()
	if started == 0 || v.WindowStart.IsZero() {
		return false, "before_playback", nil
	}
	after := v.WindowStart.Sub(time.Unix(0, started))
	ms := after.Milliseconds()
	offset := &ms
	if after < 0 {
		return false, "before_playback", offset
	}
	if v.Enrolled {
		return true, "enrolled", offset
	}
	return false, "not_enrolled", offset
}

func traceInterrupt(req interruptRequest, id events.ResponseEnvelope) {
	record := struct {
		interruptDiagnostic
		SessionID     string `json:"session_id"`
		ResponseID    string `json:"response_id"`
		Callback      int64  `json:"callback_sequence"`
		CallbackKnown bool   `json:"callback_known"`
	}{req.Diagnostic, id.SessionID, id.ResponseID, req.Source.CallbackSequence, req.Source.CallbackKnown}
	// No samples, transcript, speaker name, or enrollment data are included.
	data, err := json.Marshal(record)
	if err == nil {
		log.Printf("obey-voice: barge_in_decision %s", data)
	}
}
