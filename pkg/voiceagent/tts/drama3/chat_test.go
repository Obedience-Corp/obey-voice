package drama3

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

func chatProvider(t *testing.T, handler http.HandlerFunc) *Provider {
	t.Helper()
	p := provider(t, handler)
	p.chat = &chatEngine{slot: make(chan struct{}, 1)}
	return p
}

func flush(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	if err := http.NewResponseController(w).Flush(); err != nil {
		t.Error(err)
	}
}

func TestChatStreamsWhileTheEngineIsStillGenerating(t *testing.T) {
	heard := make(chan struct{})
	p := chatProvider(t, func(w http.ResponseWriter, r *http.Request) {
		var got speechRequest
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got.Format != "pcm" || got.StreamFormat != "audio" || got.Input != "[laughs] Hi." {
			t.Errorf("request = %+v, %v", got, err)
		}
		_, _ = w.Write([]byte{0, 0x40, 0}) // one sample and half of the next
		flush(t, w)
		select {
		case <-heard:
		case <-t.Context().Done():
		}
		_, _ = w.Write([]byte{0xC0})
	})
	stream, err := p.Synthesize(t.Context(), "[laughs] Hi.")
	if err != nil {
		t.Fatal(err)
	}
	got := slices.Clone(<-stream.Frames())
	close(heard)
	for frame := range stream.Frames() {
		got = append(got, frame...)
	}
	if err := stream.Err(); err != nil || !slices.Equal(got, []float32{0.5, -0.5}) || !stream.Incremental() {
		t.Errorf("samples %v, err %v, incremental %v", got, err, stream.Incremental())
	}
}

func TestChatFailuresReachTheStream(t *testing.T) {
	for name, tt := range map[string]struct {
		handler http.HandlerFunc
		kind    tts.ProviderErrorKind
	}{
		"engine error": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, tts.ProviderErrorWorker},
		"silence":      {func(http.ResponseWriter, *http.Request) {}, tts.ProviderErrorMalformed},
		"half sample":  {func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte{1, 2, 3}) }, tts.ProviderErrorMalformed},
		"dies midway": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte{1, 2})
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		}, tts.ProviderErrorWorker},
	} {
		t.Run(name, func(t *testing.T) {
			stream, err := chatProvider(t, tt.handler).Synthesize(t.Context(), "Hi.")
			if err != nil {
				t.Fatal(err)
			}
			for range stream.Frames() {
			}
			if !tts.IsProviderErrorKind(stream.Err(), tt.kind) {
				t.Errorf("stream error = %v, want kind %s", stream.Err(), tt.kind)
			}
		})
	}
}

func TestInterruptingFreesTheEngine(t *testing.T) {
	dropped := make(chan struct{})
	first := true
	p := chatProvider(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte{1, 0})
		if first {
			first = false
			flush(t, w)
			<-r.Context().Done()
			close(dropped)
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	stream, err := p.Synthesize(ctx, "A long story.")
	if err != nil {
		t.Fatal(err)
	}
	<-stream.Frames()
	cancel()
	<-dropped
	next, err := p.Synthesize(t.Context(), "Yes?")
	if err != nil {
		t.Fatal(err)
	}
	for range next.Frames() {
	}
	if err := next.Err(); err != nil {
		t.Errorf("after an interruption: %v", err)
	}
	if !tts.IsProviderErrorKind(stream.Err(), tts.ProviderErrorCanceled) {
		t.Errorf("interrupted stream error = %v, want canceled", stream.Err())
	}
}

func TestSpeechYieldsOnlyToAModelOnThisMachine(t *testing.T) {
	for _, tt := range []struct {
		provider, host, model string
		want                  bool
	}{
		{"ollama", "", "qwen", true},
		{"ollama", "http://127.0.0.1:11434", "qwen", true},
		{"ollama", "http://gpu-box:11434", "qwen", false},
		{"ollama", "", "big-model:cloud", false},
		{"claude", "", "", false},
	} {
		if got := chatModelIsHere(&config.Config{BrainProvider: tt.provider, OllamaHost: tt.host, OllamaModel: tt.model}); got != tt.want {
			t.Errorf("%+v: %v", tt, got)
		}
	}
}

func TestChatNeedsAVoiceBeforeAnEngine(t *testing.T) {
	_, _, err := NewChat(&config.Config{ModelsDir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "needs a voice") {
		t.Errorf("error = %v", err)
	}
}

func TestRegisteredVoicesAreListedWithoutTheEngine(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"zoe", "ann"} {
		if _, err := save(t, dir, name, "Hello.", 2, false); err != nil {
			t.Fatal(err)
		}
	}
	voices, err := tts.StaticVoicesFor(&config.Config{ModelsDir: dir}, config.Drama3ProviderName, "", "")
	if err != nil || len(voices) != 2 || voices[0].Name != "ann" || voices[1].Name != "zoe" {
		t.Errorf("voices = %+v, %v", voices, err)
	}
}
