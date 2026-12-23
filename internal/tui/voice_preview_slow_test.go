package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
	tea "github.com/charmbracelet/bubbletea"
)

// slowPreview is a Drama 3 preview whose engine loads until loaded is closed.
func slowPreview(t *testing.T) (p *voicePreview, loaded chan struct{}, released chan string, play func(voice string) chan voicePreviewDoneMsg) {
	t.Helper()
	loaded, released = make(chan struct{}), make(chan string, 8)
	loading := make(chan struct{}, 8)
	player := newFakePreviewPlayer()
	p = &voicePreview{
		newPreviewPlayer: func() audio.Engine { return player },
		ensure:           func(context.Context, *config.Config, func(string, float64)) error { return nil },
		newTTS: func(cfg *config.Config) (tts.Provider, func(), error) {
			voice := config.TTSVoiceFor(cfg, config.Drama3ProviderName)
			loading <- struct{}{}
			<-loaded
			return fakePreviewTTS{}, func() { released <- voice }, nil
		},
	}
	play = func(voice string) chan voicePreviewDoneMsg {
		done := make(chan voicePreviewDoneMsg, 1)
		batch, ok := p.start(config.Config{TTSProvider: config.Drama3ProviderName}, tts.Voice{Name: voice})().(tea.BatchMsg)
		if !ok || len(batch) != 2 {
			t.Fatalf("a slow preview did not start with its progress")
		}
		go func() { done <- batch[0]().(voicePreviewDoneMsg) }()
		await(t, "the engine to start loading", loading)
		return done
	}
	return p, loaded, released, play
}

func await[T any](t *testing.T, what string, from chan T) T {
	t.Helper()
	select {
	case got := <-from:
		return got
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

func nothingReleased(t *testing.T, released <-chan string) {
	t.Helper()
	select {
	case voice := <-released:
		t.Fatalf("the engine of %s was let go", voice)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestASlowPreviewSaysWhatItIsDoing(t *testing.T) {
	p, loaded, _, play := slowPreview(t)
	defer p.close()
	done := play("gravel")
	p.progress.began = time.Now().Add(-12 * time.Second)
	text, next := p.tick(voicePreviewTickMsg{p.previewID})
	if !strings.Contains(text, "Loading Drama 3") || !strings.Contains(text, "12 s") || next == nil {
		t.Fatalf("while loading: %q", text)
	}
	if p.label() != "preparing gravel" {
		t.Fatalf("label while loading: %q", p.label())
	}
	close(loaded)
	msg := await(t, "the preview", done)
	if text, _ = p.tick(voicePreviewTickMsg{p.previewID}); !strings.Contains(text, "Playing gravel") {
		t.Fatalf("while playing: %q", text)
	}
	id := p.previewID
	if !p.applyDone(msg) || msg.message != "Previewed gravel" {
		t.Fatalf("done: %+v", msg)
	}
	if text, next = p.tick(voicePreviewTickMsg{id}); text != "" || next != nil {
		t.Fatalf("still says %q after the end", text)
	}
}

func TestStoppingASlowPreviewKeepsWhatItLoaded(t *testing.T) {
	p, loaded, released, play := slowPreview(t)
	first := play("gravel")
	stale := p.previewID
	p.cancel()
	second := play("whisper")
	if text, _ := p.tick(voicePreviewTickMsg{stale}); text != "" {
		t.Fatalf("the stopped preview still says %q", text)
	}
	close(loaded)
	if msg := await(t, "the stopped preview", first); msg.message != "" {
		t.Fatalf("the stopped preview says %q", msg.message)
	}
	if msg := await(t, "the second preview", second); msg.message != "Previewed whisper" {
		t.Fatalf("the second preview says %q", msg.message)
	}
	// One hold on the engine stays: it is never without a user in between.
	await(t, "the older hold to be let go", released)
	nothingReleased(t, released)
	p.close()
	await(t, "the engine to be let go with the screen", released)
}

func TestLeavingTheScreenLetsGoOfAnEngineThatStillLoads(t *testing.T) {
	p, loaded, released, play := slowPreview(t)
	done := play("gravel")
	p.close()
	close(loaded)
	await(t, "the preview", done)
	if got := await(t, "the engine to be let go", released); got != "gravel" {
		t.Fatalf("let go of %s", got)
	}
}

func TestAFastPreviewShowsNoProgress(t *testing.T) {
	m := listPreviewModel(t)
	defer m.preview.close()
	if cmd := m.previewSelectedPersona(); cmd == nil || m.preview.progress != nil || m.message != "Preparing preview · p stops" {
		t.Fatalf("message %q, progress %v", m.message, m.preview.progress)
	}
}
