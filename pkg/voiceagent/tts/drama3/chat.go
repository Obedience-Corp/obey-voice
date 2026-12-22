package drama3

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audiocpp"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/ollamamem"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// chatSampleRate is the model's output rate. Streamed PCM carries no header.
const chatSampleRate = 44100

// chatEngine is one loaded model. Every conversation provider in this process
// uses the same one, so changing persona or previewing a voice never loads a
// second 25 GB copy.
type chatEngine struct {
	server *audiocpp.Server
	model  string
	// offloaded engines make speech slower than it plays.
	offloaded bool
	// slot serializes requests here, where a waiting one can still be
	// cancelled; the engine runs one at a time anyway.
	slot chan struct{}
	refs int // guarded by chatMu
}

var (
	chatMu     sync.Mutex
	chatLoaded *chatEngine
)

// NewChat loads the configured voice and joins the shared engine, starting it
// if this is its first user. The returned func leaves it; the last one out
// frees the memory.
func NewChat(cfg *config.Config) (*Provider, func(), error) {
	modelsDir, voice, err := configuredVoice(cfg)
	if err != nil {
		return nil, nil, err
	}
	engine, err := joinChatEngine(modelsDir)
	if err != nil {
		return nil, nil, fail(tts.ProviderErrorUnavailable, err)
	}
	p := &Provider{
		modelsDir: modelsDir, voice: voice,
		base: audiocpp.BaseURL, client: engine.server.Client,
		explain: engine.server.Explain, running: engine.server.Running,
		close: sync.OnceFunc(engine.leave),
		chat:  engine, yields: chatModelIsHere(cfg),
	}
	return p, p.close, nil
}

func joinChatEngine(modelsDir string) (*chatEngine, error) {
	chatMu.Lock()
	defer chatMu.Unlock()
	if e := chatLoaded; e != nil && e.server.Running() && strings.HasPrefix(e.model, modelsDir) {
		e.refs++
		return e, nil
	}
	ctx := context.Background()
	options, err := audiocpp.Drama3Options(ctx, modelsDir)
	if err != nil {
		return nil, err
	}
	options.Streaming = true
	server, err := audiocpp.Start(ctx, options)
	if err != nil {
		return nil, err
	}
	chatLoaded = &chatEngine{
		server: server, model: options.Model, offloaded: options.Offloaded,
		slot: make(chan struct{}, 1), refs: 1,
	}
	return chatLoaded, nil
}

func (e *chatEngine) leave() {
	chatMu.Lock()
	defer chatMu.Unlock()
	if e.refs--; e.refs > 0 {
		return
	}
	if chatLoaded == e {
		chatLoaded = nil
	}
	e.server.Close()
}

// chatModelIsHere reports whether the conversation's own model runs on this
// machine, where it competes with speech for the GPU.
func chatModelIsHere(cfg *config.Config) bool {
	if !strings.EqualFold(strings.TrimSpace(cfg.BrainProvider), "ollama") {
		return false
	}
	model := strings.ToLower(cfg.OllamaModel)
	if strings.HasSuffix(model, ":cloud") || strings.HasSuffix(model, "-cloud") {
		return false
	}
	_, loopback := ollamamem.NormalizeHost(cfg.OllamaHost)
	return loopback
}

// stream starts one request and fills out while the engine generates.
func (p *Provider) stream(ctx context.Context, out *audio.PCMStream, body speechRequest) error {
	body.Format, body.StreamFormat = "pcm", "audio"
	// Slower than playback, a sentence has to be complete before it starts.
	out.SetIncremental(!p.chat.offloaded)
	if err := out.SetSampleRate(chatSampleRate); err != nil {
		return err
	}
	go func() { out.CloseWithError(p.streamInto(ctx, out, body)) }()
	return nil
}

func (p *Provider) streamInto(ctx context.Context, out *audio.PCMStream, body speechRequest) error {
	select {
	case p.chat.slot <- struct{}{}:
		defer func() { <-p.chat.slot }()
	case <-ctx.Done():
		return fail(tts.ProviderErrorCanceled, ctx.Err())
	}
	answer, err := p.post(ctx, body)
	if err != nil {
		return err
	}
	defer answer.Close()
	buf := make([]byte, 32<<10)
	held, made, playing := 0, 0, false
	start := newLead(body.Input)
	var waiting []float32
	for {
		n, readErr := answer.Read(buf[held:])
		n += held
		samples := make([]float32, n/2)
		for i := range samples {
			samples[i] = float32(int16(binary.LittleEndian.Uint16(buf[2*i:]))) / 32768
		}
		if held = n % 2; held == 1 {
			buf[0] = buf[n-1]
		}
		made += len(samples)
		if len(samples) > 0 && !playing {
			waiting = append(waiting, samples...)
			samples = nil
			playing = start.ready(time.Now(), float64(made)/chatSampleRate)
		}
		if playing || readErr != nil {
			samples, waiting = append(waiting, samples...), nil
		}
		if len(samples) > 0 {
			if err := out.Write(samples); err != nil {
				if ctx.Err() != nil {
					return fail(tts.ProviderErrorCanceled, ctx.Err())
				}
				return err
			}
		}
		switch {
		case readErr == nil:
		case !errors.Is(readErr, io.EOF):
			return p.transportError(ctx, readErr)
		case held != 0:
			return fail(tts.ProviderErrorMalformed, errors.New("the engine's audio ended in the middle of a sample"))
		case made == 0:
			return fail(tts.ProviderErrorMalformed, errors.New("the engine returned no audio"))
		default:
			return nil
		}
	}
}

// ProviderName is the configured provider id.
func (p *Provider) ProviderName() string { return config.Drama3ProviderName }

// ModelTier is empty: there is one model.
func (p *Provider) ModelTier() string { return "" }

// YieldsToChatModel reports whether speech should wait while the chat model is
// writing. Measured on an M4 Max, sharing the GPU cut speech from 1.3x to
// 0.65x real time.
func (p *Provider) YieldsToChatModel() bool { return p.yields }

// FirstAudioGrace is the stall budget for a segment of unstated length.
func (p *Provider) FirstAudioGrace() time.Duration {
	return p.FirstAudioGraceForChars(tts.TypicalSegmentChars)
}

// FirstAudioGraceForChars allows for a sentence held until it can play through
// and queued behind another, on a GPU busy with other work. It only catches an
// engine that hangs: one that dies fails its request at once.
func (p *Provider) FirstAudioGraceForChars(chars int) time.Duration {
	if chars <= 0 {
		chars = tts.TypicalSegmentChars
	}
	return 2*time.Minute + time.Duration(6*float64(chars)/tts.SpeechCharsPerSecond*float64(time.Second))
}

// Capabilities describes what the engine can do.
func (p *Provider) Capabilities() tts.ProviderCapabilities {
	return tts.ProviderCapabilities{
		Provider:             config.Drama3ProviderName,
		Model:                audiocpp.Drama3File,
		ModelReady:           p.Available(),
		Modes:                []tts.VoiceModeCapability{{ID: tts.VoiceModeStatic, Voices: p.ListVoices("", "")}},
		SampleRates:          []int{chatSampleRate},
		SupportsPreview:      true,
		SupportsStreaming:    p.chat != nil && !p.chat.offloaded,
		SupportsCancellation: true,
		SupportsVocalTags:    true,
	}
}

// Status reports readiness for the Settings screen and doctor.
func (p *Provider) Status() tts.ProviderStatus {
	ready := p.Available()
	detail := fmt.Sprintf("voice %s", p.voice)
	if !ready {
		detail = "the engine is not running"
	}
	return tts.ProviderStatus{Provider: config.Drama3ProviderName, Available: ready, ModelReady: ready, Detail: detail}
}
