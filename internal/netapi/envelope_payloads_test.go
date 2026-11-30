package netapi

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

// TestEncodeEventPayloadsRoundTrip covers the two events that used to reach
// clients as a bare {"type":…} (OV0005 E1). Degenerate payloads come first:
// the encoder must carry them verbatim rather than drop the key, because a
// client distinguishes "field absent" (old serve) from "field empty".
func TestEncodeEventPayloadsRoundTrip(t *testing.T) {
	tests := []struct {
		name  string
		event events.Event
		want  map[string]any
	}{
		{
			name:  "response_delta empty text still carries the key",
			event: events.ResponseDelta{},
			want:  map[string]any{"type": "response_delta", "text": ""},
		},
		{
			name:  "thinking_delta empty text still carries the key",
			event: events.ThinkingDelta{},
			want:  map[string]any{"type": "thinking_delta", "text": ""},
		},
		{
			name:  "thinking_delta text survives",
			event: events.ThinkingDelta{Text: "The user said hi."},
			want:  map[string]any{"type": "thinking_delta", "text": "The user said hi."},
		},
		{
			name:  "response_speakable_started elapsed_ms",
			event: events.ResponseSpeakableStarted{Elapsed: 1500 * time.Millisecond},
			want:  map[string]any{"type": "response_speakable_started", "elapsed_ms": float64(1500)},
		},
		{
			name:  "response_speakable_started zero elapsed still carries the key",
			event: events.ResponseSpeakableStarted{},
			want:  map[string]any{"type": "response_speakable_started", "elapsed_ms": float64(0)},
		},
		{
			name:  "audio_level zero level still carries the key",
			event: events.AudioLevel{Source: "input"},
			want:  map[string]any{"type": "audio_level", "source": "input", "level": float64(0)},
		},
		{
			name:  "audio_level unknown source is passed through, not defaulted",
			event: events.AudioLevel{Source: "", Level: 0.5},
			want:  map[string]any{"type": "audio_level", "source": "", "level": 0.5},
		},
		{
			name:  "response_delta multi-byte text survives",
			event: events.ResponseDelta{Text: "héllo — 世界"},
			want:  map[string]any{"type": "response_delta", "text": "héllo — 世界"},
		},
		{
			name:  "audio_level input level",
			event: events.AudioLevel{Source: "input", Level: 0.42},
			want:  map[string]any{"type": "audio_level", "source": "input", "level": 0.42},
		},
		{
			name:  "audio_level output level",
			event: events.AudioLevel{Source: "output", Level: 1},
			want:  map[string]any{"type": "audio_level", "source": "output", "level": float64(1)},
		},
		{
			name:  "speaking_interrupted since_playback_start_ms",
			event: events.SpeakingInterrupted{Reason: "barge-in", SincePlaybackStart: 1500 * time.Millisecond},
			want:  map[string]any{"type": "speaking_interrupted", "reason": "barge-in", "since_playback_start_ms": float64(1500)},
		},
		{
			name:  "speaking_interrupted zero since_playback_start still carries the key",
			event: events.SpeakingInterrupted{Reason: "remote_interrupt"},
			want:  map[string]any{"type": "speaking_interrupted", "reason": "remote_interrupt", "since_playback_start_ms": float64(0)},
		},
		{
			name:  "turn_interrupted since_playback_start_ms",
			event: events.TurnInterrupted{Reason: "barge-in", SincePlaybackStart: 250 * time.Millisecond},
			want:  map[string]any{"type": "turn_interrupted", "reason": "barge-in", "since_playback_start_ms": float64(250)},
		},
		{
			name:  "turn_interrupted zero since_playback_start still carries the key",
			event: events.TurnInterrupted{Reason: "client_silent"},
			want:  map[string]any{"type": "turn_interrupted", "reason": "client_silent", "since_playback_start_ms": float64(0)},
		},
		{
			name:  "timer_fired carries its timer and notice",
			event: events.TimerFired{ID: "2", Label: "tea", DueAt: time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC), Late: 90 * time.Second, Message: "Reminder from 3:00 PM: tea."},
			want: map[string]any{"type": "timer_fired", "id": "2", "label": "tea", "due_at": "2026-11-28T15:00:00Z",
				"late_ms": float64(90000), "message": "Reminder from 3:00 PM: tea."},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := marshalEvent(tt.event)
			if err != nil {
				t.Fatalf("marshalEvent: %v", err)
			}
			var got map[string]any
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatalf("unmarshal %s: %v", data, err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("envelope = %v, want %v", got, tt.want)
			}
			for k, v := range tt.want {
				if got[k] != v {
					t.Errorf("field %q = %v (%T), want %v (%T)", k, got[k], got[k], v, v)
				}
			}
		})
	}
}

func TestTurnMetricsClockKeysArePresentAtZero(t *testing.T) {
	env := encodeEvent(events.TurnMetrics{})
	want := map[string]any{
		"first_token_ms":       int64(0),
		"first_think_ms":       int64(0),
		"first_speakable_ms":   int64(0),
		"first_admit_ms":       int64(0),
		"synth_first_frame_ms": int64(0),
		"ttfa_ms":              int64(0),
		"audible_sink":         "none",
		"think_leak":           0,
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("turn_metrics %q = %v (%T), want %v (%T)", k, env[k], env[k], v, v)
		}
	}
}

// The turn's chunking shape rides the same envelope as its latency, so a
// remote bench can read a grouping change without the per-segment array.
func TestTurnMetricsEnvelopeCarriesSegmentShape(t *testing.T) {
	env := encodeEvent(events.TurnMetrics{SegmentCount: 4, MedianSegmentChars: 96, ShortBoundaries: 1})
	for key, want := range map[string]any{
		"segment_count": 4, "median_segment_chars": 96, "short_boundaries": 1,
	} {
		if env[key] != want {
			t.Errorf("turn_metrics %q = %v, want %v", key, env[key], want)
		}
	}
}

func TestSpeechDiagnosticEnvelopeCarriesAttribution(t *testing.T) {
	env := encodeEvent(events.SpeechDiagnostic{
		Symptom: "synthesis_starvation", Cause: "synthesis", Confidence: "high",
		Provider: "qwen3-tts", Scope: "session", ActionCode: "qwen_speech_recovery",
		DedupeKey: "qwen3-tts|0.6b|local|stream=false|synthesis", Message: "advice",
		EngineRTF: 1.4, Gap: 2 * time.Second, SampleCount: 3, AudioSeconds: 6,
		Exclusions: []string{"none"},
	})
	for key, want := range map[string]any{
		"type": "speech_diagnostic", "cause": "synthesis", "provider": "qwen3-tts",
		"action_code": "qwen_speech_recovery", "gap_ms": int64(2000), "sample_count": 3,
	} {
		if env[key] != want {
			t.Errorf("envelope[%q] = %v, want %v", key, env[key], want)
		}
	}
}

func TestMarshalTurnMetricsCarriesSegmentEvidence(t *testing.T) {
	data, err := marshalEvent(events.TurnMetrics{
		Underruns: 3,
		Segments: []events.SegmentMetric{{
			Index: 2, Provider: "kokoro", Tier: "fallback", Place: "remote", WorkerStreaming: true,
			TextReadyElapsed: 1250 * time.Millisecond, WarmState: events.WarmStateUnknown,
			Error: "provider timeout", Exclusions: []string{"warm comparison unavailable"},
			WholeSentencePlayback: true, Fallback: true, Underruns: 2, GapElapsed: 400 * time.Millisecond,
			GapCause: "unknown", Gaps: []events.SpeechGap{{
				StartElapsed: 3 * time.Second, EndElapsed: 3400 * time.Millisecond, Cause: "unknown",
			}},
		}},
	})
	if err != nil {
		t.Fatalf("marshalEvent: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got["underruns"] != float64(3) {
		t.Fatalf("turn underruns = %v, want 3", got["underruns"])
	}
	segments, ok := got["segments"].([]any)
	if !ok || len(segments) != 1 {
		t.Fatalf("segments = %v, want one segment", got["segments"])
	}
	seg := segments[0].(map[string]any)
	for key, want := range map[string]any{
		"i": 2., "provider": "kokoro", "tier": "fallback", "place": "remote", "streaming": true,
		"text_ready_ms": 1250., "warm_state": "unknown", "error": "provider timeout",
		"whole_sentence_playback": true, "fallback": true, "underruns": 2., "gap_ms": 400., "gap_cause": "unknown",
	} {
		if seg[key] != want {
			t.Errorf("segment[%q] = %v, want %v", key, seg[key], want)
		}
	}
	if got, ok := seg["exclusions"].([]any); !ok || len(got) != 1 || got[0] != "warm comparison unavailable" {
		t.Errorf("segment exclusions = %v", seg["exclusions"])
	}
	gaps, ok := seg["gaps"].([]any)
	if !ok || len(gaps) != 1 {
		t.Fatalf("segment gaps = %v, want one interval", seg["gaps"])
	}
	gap := gaps[0].(map[string]any)
	if gap["start_ms"] != float64(3000) || gap["end_ms"] != float64(3400) || gap["cause"] != "unknown" {
		t.Errorf("gap = %v", gap)
	}
}

// TestEncodeEventLeavesOtherShapesAlone guards the E1 blast radius: adding two
// cases to a closed switch must not change any other event's envelope.
func TestEncodeEventLeavesOtherShapesAlone(t *testing.T) {
	tests := []struct {
		event events.Event
		want  []string
	}{
		{events.ThinkingStarted{}, []string{"type"}},
		{events.ConversationCleared{}, []string{"type"}},
		{events.TranscriptPartial{Text: "part"}, []string{"type", "text"}},
		{events.ResponseStreamingStarted{}, []string{"type", "elapsed_ms"}},
		{events.ResponseSpeakableStarted{}, []string{"type", "elapsed_ms"}},
		{events.SpeakingStarted{Text: "hi"}, []string{"type", "text"}},
		{events.TurnInterrupted{Reason: "remote_interrupt"}, []string{"type", "reason", "since_playback_start_ms"}},
		{events.SpeakingInterrupted{Reason: "remote_interrupt"}, []string{"type", "reason", "since_playback_start_ms"}},
	}

	for _, tt := range tests {
		env := encodeEvent(tt.event)
		if len(env) != len(tt.want) {
			t.Errorf("%T: envelope = %v, want keys %v", tt.event, env, tt.want)
			continue
		}
		for _, k := range tt.want {
			if _, ok := env[k]; !ok {
				t.Errorf("%T: envelope %v missing key %q", tt.event, env, k)
			}
		}
	}
}

// wireFixture is one live capture under testdata/wire: server→client frames,
// verbatim bytes, one per line, in arrival order.
func wireFixture(t *testing.T, name string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "wire", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var frames []map[string]any
	for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var env map[string]any
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			t.Fatalf("%s line %d is not a JSON envelope: %v", name, i+1, err)
		}
		if _, ok := env["type"].(string); !ok {
			t.Fatalf("%s line %d has no type discriminator: %s", name, i+1, line)
		}
		frames = append(frames, env)
	}
	return frames
}

// TestWireFixturesCarryPayloads is the E1 regression a unit test cannot give:
// these frames came off a real socket, so a payload that is dropped between
// the bus and the wire fails here even when encodeEvent looks right.
func TestWireFixturesCarryPayloads(t *testing.T) {
	tests := []struct {
		fixture   string
		eventType string
		fields    []string
	}{
		{"text_turn.jsonl", "response_delta", []string{"text"}},
		{"voice_turn.jsonl", "audio_level", []string{"source", "level"}},
	}

	for _, tt := range tests {
		t.Run(tt.fixture+"/"+tt.eventType, func(t *testing.T) {
			seen := 0
			for _, env := range wireFixture(t, tt.fixture) {
				if env["type"] != tt.eventType {
					continue
				}
				seen++
				if len(env) != len(tt.fields)+1 {
					t.Errorf("%s frame = %v, want type plus %v", tt.eventType, env, tt.fields)
				}
				for _, f := range tt.fields {
					if _, ok := env[f]; !ok {
						t.Errorf("%s frame %v is missing %q — the payload was dropped on the wire", tt.eventType, env, f)
					}
				}
			}
			if seen == 0 {
				t.Fatalf("%s contains no %s frame; re-capture it", tt.fixture, tt.eventType)
			}
		})
	}
}

// TestWireFixtureLevelsAreUsable pins what a client may assume about the level
// it now receives: a finite number in [0, 1] that actually moves.
func TestWireFixtureLevelsAreUsable(t *testing.T) {
	var levels []float64
	for _, env := range wireFixture(t, "voice_turn.jsonl") {
		if env["type"] != "audio_level" {
			continue
		}
		lvl, ok := env["level"].(float64)
		if !ok {
			t.Fatalf("level = %v (%T), want a JSON number", env["level"], env["level"])
		}
		if lvl < 0 || lvl > 1 || math.IsNaN(lvl) {
			t.Errorf("level = %v, want a finite value in [0,1]", lvl)
		}
		if env["source"] != "input" {
			t.Errorf("source = %v, want \"input\" for a mic capture", env["source"])
		}
		levels = append(levels, lvl)
	}
	if len(levels) < 2 {
		t.Fatalf("only %d audio_level frames captured; a meter needs a series", len(levels))
	}
	if levels[0] == levels[len(levels)-1] {
		t.Errorf("levels never changed (%v); the capture carries no signal", levels)
	}
}

// TestWireFixtureDeltasReconstructTheReply proves the deltas are the reply and
// not a truncated echo of it: concatenating them must yield response_ready.
func TestWireFixtureDeltasReconstructTheReply(t *testing.T) {
	var deltas strings.Builder
	final := ""
	for _, env := range wireFixture(t, "text_turn.jsonl") {
		switch env["type"] {
		case "response_delta":
			text, ok := env["text"].(string)
			if !ok {
				t.Fatalf("response_delta text = %v (%T), want a string", env["text"], env["text"])
			}
			deltas.WriteString(text)
		case "response_ready":
			final, _ = env["response"].(string)
		}
	}
	if final == "" {
		t.Fatal("fixture has no response_ready to compare against")
	}
	if got := strings.TrimSpace(deltas.String()); got != final {
		t.Errorf("deltas joined = %q, want %q", got, final)
	}
}

func TestResponseIdentitySurvivesWireEncoding(t *testing.T) {
	identity := events.ResponseEnvelope{SessionID: "conversation", ConversationEpoch: "epoch", ResponseID: "reply-1", PersonaID: "santa", DisplayName: "Santa", PromptHash: "hash", VoiceProvider: "kokoro", Voice: "am_michael"}
	encoded := encodeEvent(events.ResponseReady{Response: "Hello", Envelope: &identity})
	data, err := json.Marshal(encoded)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Response string                  `json:"response"`
		Envelope events.ResponseEnvelope `json:"response_envelope"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	identity.DisplayName = "Later rename"
	if got.Response != "Hello" || got.Envelope.ResponseID != "reply-1" || got.Envelope.DisplayName != "Santa" || got.Envelope.Voice != "am_michael" {
		t.Fatalf("wire attribution lost: %+v", got)
	}
}

func TestTodoChangedEnvelopeCarriesThePersonaAndItsItems(t *testing.T) {
	data, err := marshalEvent(events.TodoChanged{Persona: "first", Name: "First", Items: []events.TodoItem{{Text: "reply", Status: "in_progress"}}})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"type": "todo_changed", "persona": "first", "name": "First",
		"items": []any{map[string]any{"text": "reply", "status": "in_progress"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("envelope = %v, want %v", got, want)
	}
}

func TestTimersChangedEnvelopeCarriesTimersAndStopwatches(t *testing.T) {
	data, err := marshalEvent(events.TimersChanged{Timers: []events.TimerView{
		{ID: "1", Label: "tea", DueAt: time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC), Length: 10 * time.Minute},
		{ID: "2", DueAt: time.Date(2026, 11, 28, 16, 0, 0, 0, time.UTC)},
	}, Stopwatches: []events.StopwatchView{{ID: "3", Label: "run", StartedAt: time.Date(2026, 11, 28, 14, 30, 0, 0, time.UTC)}}})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"type": "timers_changed", "timers": []any{
		map[string]any{"id": "1", "label": "tea", "due_at": "2026-11-28T15:00:00Z", "length_ms": float64(600000)},
		map[string]any{"id": "2", "label": "", "due_at": "2026-11-28T16:00:00Z", "length_ms": float64(0)},
	}, "stopwatches": []any{
		map[string]any{"id": "3", "label": "run", "started_at": "2026-11-28T14:30:00Z"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("envelope = %v, want %v", got, want)
	}
}
