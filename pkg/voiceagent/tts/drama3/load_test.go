package drama3

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

func TestAVoiceLoadingBehindSpeaksOnceItIsThere(t *testing.T) {
	p := chatProvider(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, 2*sampleRate)) })
	closed := false
	p.close = func() { closed = true }
	arrive := make(chan struct{})
	end := p.loadBehind(func(context.Context) error { <-arrive; return nil })

	if _, _, loading := tts.StillLoading(p); !loading || p.Available() || p.Status().Detail != "the voice is still loading" {
		t.Fatalf("loading %v, available %v, status %+v", loading, p.Available(), p.Status())
	}
	gaveUp, cancel := context.WithCancel(t.Context())
	cancel()
	var failure *tts.ProviderError
	if _, err := p.Synthesize(gaveUp, "Hi."); !errors.As(err, &failure) || failure.Kind != tts.ProviderErrorCanceled {
		t.Fatalf("giving up on the wait: %v", err)
	}
	close(arrive)
	stream, err := p.Synthesize(t.Context(), "Hi.")
	if err != nil {
		t.Fatal(err)
	}
	for range stream.Frames() {
	}
	if _, _, loading := tts.StillLoading(p); loading || !p.Available() || p.LoadError() != nil {
		t.Errorf("after the load: loading %v, available %v, error %v", loading, p.Available(), p.LoadError())
	}
	if end(); !closed {
		t.Error("the engine was not left")
	}
}

func TestAFailedLoadIsReportedAndLeavesNoEngine(t *testing.T) {
	p := &Provider{}
	end := p.loadBehind(func(context.Context) error { return errors.New("no memory") })
	if _, err := p.Synthesize(t.Context(), "Hi."); err == nil || p.LoadError() == nil || p.Available() {
		t.Errorf("speech %v, load %v, available %v", err, p.LoadError(), p.Available())
	}
	end()
}

func TestLeavingDuringTheLoadStopsIt(t *testing.T) {
	p := &Provider{}
	end := p.loadBehind(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() })
	end()
	if !errors.Is(p.LoadError(), context.Canceled) {
		t.Errorf("load ended with %v", p.LoadError())
	}
}

func TestOpenChatSaysAtOnceWhatIsMissing(t *testing.T) {
	dir := t.TempDir()
	if _, err := save(t, dir, "narrator", "Hello there.", 2, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := OpenChat(&config.Config{ModelsDir: dir, TTSProvider: config.Drama3ProviderName, Drama3Voice: "narrator"}); err == nil {
		t.Error("opened without an engine")
	}
}
