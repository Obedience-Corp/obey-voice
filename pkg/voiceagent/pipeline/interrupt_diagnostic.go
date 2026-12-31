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
	// WordGate is how the reply's own words settled it: new_words, or
	// timeout/error when recognition could not. Empty when not consulted.
	WordGate string `json:"word_gate,omitempty"`
}

// speakerGate is one speaker-policy decision. windowStart and windowMS
// describe the consulted verdict's analysis window when it had one.
type speakerGate struct {
	allowed     bool
	gate        string
	windowStart time.Time
	windowMS    *int64
}

// Enrolled-only requires a fresh positive match from a window that began after
// the reply started playing: an earlier window heard the user's last question,
// not the sound that tripped the detector. Missing recognition must not admit
// playback echo as a human interruption. A nil source is anyone mode.
func (c *interruptController) speakerDecision() speakerGate {
	if c.speakerVerdict == nil {
		return speakerGate{allowed: true, gate: "not_configured"}
	}
	v := c.speakerVerdict()
	if !v.Healthy {
		return speakerGate{gate: "unhealthy"}
	}
	if !v.HasVerdict {
		return speakerGate{gate: "no_verdict"}
	}
	if v.At.IsZero() || (c.verdictMaxAge > 0 && time.Since(v.At) > c.verdictMaxAge) {
		return speakerGate{gate: "stale"}
	}
	started := c.playbackStart.Load()
	if started == nil || v.WindowStart.IsZero() {
		return speakerGate{gate: "before_playback"}
	}
	after := v.WindowStart.Sub(*started)
	ms := after.Milliseconds()
	result := speakerGate{windowStart: v.WindowStart, windowMS: &ms}
	switch {
	case after < 0:
		result.gate = "before_playback"
	case v.Enrolled:
		result.allowed, result.gate = true, "enrolled"
	default:
		result.gate = "not_enrolled"
	}
	return result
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
