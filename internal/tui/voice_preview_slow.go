package tui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// Drama 3 reads 25 GB before it speaks. A preview of it says what it is doing,
// and its engine stays for the next preview, also when the first was stopped
// while it loaded.

// previewEngineIdle is how long the engine stays, with its memory, after the
// last preview.
const previewEngineIdle = 5 * time.Minute

func loadsSlowly(cfg *config.Config) bool {
	return strings.EqualFold(activeTTSProvider(cfg), config.Drama3ProviderName)
}

// heldEngine keeps the engine of the last preview running.
type heldEngine struct {
	mu      sync.Mutex
	closed  bool
	release func()
	idle    *time.Timer
}

// keep takes over a preview's hold on the engine, in place of the one before.
func (h *heldEngine) keep(release func()) {
	if release == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		release()
		return
	}
	h.letGo()
	h.release = release
	var idle *time.Timer
	idle = time.AfterFunc(previewEngineIdle, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.idle == idle {
			h.letGo()
		}
	})
	h.idle = idle
}

func (h *heldEngine) letGo() {
	if h.release != nil {
		h.idle.Stop()
		h.release()
		h.release = nil
	}
}

// close also lets go of an engine that is still loading, once it has.
func (h *heldEngine) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	h.letGo()
}

const (
	previewLoading int32 = iota
	previewMaking
	previewPlaying
)

type previewProgress struct {
	step  atomic.Int32
	began time.Time
}

func (p *previewProgress) text(voice string) string {
	seconds := int(time.Since(p.began).Seconds())
	switch p.step.Load() {
	case previewLoading:
		return fmt.Sprintf("Loading Drama 3, which can take a minute or more · %d s · p stops", seconds)
	case previewMaking:
		return fmt.Sprintf("Making the sample · %d s · p stops", seconds)
	}
	return "Playing " + voice + " · p stops"
}

type voicePreviewTickMsg struct{ id int64 }

func previewTick(id int64) tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return voicePreviewTickMsg{id} })
}

// tick is what to show now, and the next tick. Both are empty once the preview
// is over.
func (p *voicePreview) tick(msg voicePreviewTickMsg) (string, tea.Cmd) {
	if msg.id != p.previewID || p.progress == nil || p.previewing == "" {
		return "", nil
	}
	return p.progress.text(p.previewing), previewTick(msg.id)
}

func (p *voicePreview) startingText() string {
	if p.progress == nil {
		return "Preparing preview · p stops"
	}
	return p.progress.text(p.previewing)
}

// label is the voice being previewed, with a note only once it can be heard.
func (p *voicePreview) label() string {
	if p.progress != nil && p.progress.step.Load() != previewPlaying {
		return "preparing " + p.previewing
	}
	return "♫ " + p.previewing
}

func (p *voicePreview) startSlow(ctx context.Context, cfg *config.Config, voice tts.Voice, player audio.Engine) tea.Cmd {
	if p.engine == nil {
		p.engine = &heldEngine{}
	}
	engine, progress := p.engine, &previewProgress{began: time.Now()}
	p.progress = progress
	load := p.provider()
	newTTS := func(cfg *config.Config) (tts.Provider, func(), error) {
		provider, release, err := load(cfg)
		if err != nil {
			return provider, release, err
		}
		progress.step.Store(previewMaking)
		return provider, func() { engine.keep(release) }, nil
	}
	return tea.Batch(
		playVoicePreview(ctx, p.previewID, voice, startedPlayer{player, func() { progress.step.Store(previewPlaying) }}, cfg, p.ensure, newTTS),
		previewTick(p.previewID),
	)
}

// startedPlayer says when it is given something to play.
type startedPlayer struct {
	audio.Engine
	started func()
}

func (p startedPlayer) PlayStream(ctx context.Context, stream *audio.PCMStream) (*audio.Playback, error) {
	p.started()
	return p.Engine.PlayStream(ctx, stream)
}
