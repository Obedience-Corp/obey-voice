package drama3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audiocpp"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/ollamamem"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// sampleRate is the model's output rate. The engine's PCM carries no header.
const sampleRate = 44100

// NewChat is New for a conversation, whose speech goes ahead of narration.
func NewChat(cfg *config.Config) (*Provider, func(), error) {
	p, err := join(context.Background(), cfg, config.Drama3Keep(cfg))
	if err != nil {
		return nil, nil, err
	}
	p.live, p.yields = true, chatModelIsHere(cfg)
	return p, p.close, nil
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

// streamInto fills out while the engine generates.
func (p *Provider) streamInto(ctx context.Context, out *audio.PCMStream, body speechRequest) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-out.Abandoned():
			cancel()
		case <-ctx.Done():
		}
	}()
	_, done, err := p.turn(ctx, true)
	if err != nil {
		return p.transportError(ctx, err)
	}
	defer done()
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
		samples := pcm16(buf[:n])
		if held = n % 2; held == 1 {
			buf[0] = buf[n-1]
		}
		made += len(samples)
		if len(samples) > 0 && !playing {
			waiting = append(waiting, samples...)
			samples = nil
			playing = start.ready(time.Now(), float64(made)/sampleRate)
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
			return fail(tts.ProviderErrorMalformed, errHalfSample)
		case made == 0:
			return fail(tts.ProviderErrorMalformed, errNoAudio)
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

// ReplyGapLimit is far above the pause between sentences on a free GPU. An
// engine partly on the CPU is always slow, so it has no limit.
func (p *Provider) ReplyGapLimit() time.Duration {
	if p.loaded() && p.offloaded {
		return 0
	}
	return 10 * time.Second
}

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
		SampleRates:          []int{sampleRate},
		SupportsPreview:      true,
		SupportsStreaming:    p.live && !(p.loaded() && p.offloaded),
		SupportsCancellation: true,
		SupportsVocalTags:    true,
	}
}

// Status reports readiness for the Settings screen and doctor.
func (p *Provider) Status() tts.ProviderStatus {
	ready := p.Available()
	detail := fmt.Sprintf("voice %s", p.voice)
	switch {
	case !p.loaded():
		detail = "the voice is still loading"
	case !ready:
		detail = "the engine is not running"
	}
	return tts.ProviderStatus{Provider: config.Drama3ProviderName, Available: ready, ModelReady: ready, Detail: detail}
}
