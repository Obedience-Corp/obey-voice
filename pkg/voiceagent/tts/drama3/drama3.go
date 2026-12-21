// Package drama3 speaks through Fish Audio's Drama 3, run by the native
// audio.cpp engine. It is for narration written to a file: the model performs
// inline cues such as [sighs] and [laughs], but is too heavy to share a GPU
// with a chat model that is writing a reply.
package drama3

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audiocpp"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/textclean"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/wav"
)

// maxResponseBytes bounds one segment's WAV: over an hour of 44.1 kHz mono.
const maxResponseBytes = 512 << 20

// Provider sends one request at a time to its own audio.cpp server.
type Provider struct {
	modelsDir string
	voice     string
	seed      int64
	base      string
	client    *http.Client
	explain   func(error) error
	running   func() bool
	close     func()
}

// New loads the configured voice, then starts the engine. The voice comes
// first so a wrong name is reported before 25 GB are read. ctx bounds startup.
func New(ctx context.Context, cfg *config.Config, seed int64) (*Provider, func(), error) {
	if err := audiocpp.Supported(); err != nil {
		return nil, nil, fmt.Errorf("drama-3 %w", err)
	}
	modelsDir := config.ModelsDirFrom(cfg)
	voice := config.TTSVoiceFor(cfg, config.Drama3ProviderName)
	if voice == "" {
		return nil, nil, errors.New("drama-3 needs a voice: register a recording with `obey-voice voices register NAME --provider drama-3 --wav FILE --text \"what it says\" --consent`, then pass --voice NAME")
	}
	if _, err := LoadVoice(modelsDir, voice); err != nil {
		return nil, nil, err
	}
	options, err := audiocpp.Drama3Options(modelsDir)
	if err != nil {
		return nil, nil, err
	}
	server, err := audiocpp.Start(ctx, options)
	if err != nil {
		return nil, nil, fmt.Errorf("drama-3: %w", err)
	}
	p := &Provider{
		modelsDir: modelsDir, voice: voice, seed: seed,
		base: audiocpp.BaseURL, client: server.Client,
		explain: server.Explain, running: server.Running, close: server.Close,
	}
	return p, p.close, nil
}

// Available reports whether the engine is still running.
func (p *Provider) Available() bool { return p.running() }

// ListVoices returns the registered voices.
func (p *Provider) ListVoices(locale, _ string) []tts.Voice {
	voices, err := ListVoices(p.modelsDir)
	if err != nil {
		return nil
	}
	var out []tts.Voice
	for _, v := range voices {
		if strings.HasPrefix(v.Locale, locale) {
			out = append(out, tts.Voice{Name: v.Name, FriendlyName: v.Name, Locale: v.Locale, Kind: v.Provenance.Kind})
		}
	}
	return out
}

// Synthesize speaks text in the configured voice.
func (p *Provider) Synthesize(ctx context.Context, text string) (*audio.PCMStream, error) {
	result, err := p.SynthesizeRequest(ctx, tts.SynthesisRequest{Text: text})
	return result.Stream, err
}

type speechRequest struct {
	Model         string   `json:"model"`
	Input         string   `json:"input"`
	Seed          int64    `json:"seed"`
	VoiceRef      voiceRef `json:"voice_ref"`
	ReferenceText string   `json:"reference_text"`
}

type voiceRef struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

// SynthesizeRequest generates the whole segment before returning, so a failure
// is an error here rather than audio that stops early.
func (p *Provider) SynthesizeRequest(ctx context.Context, req tts.SynthesisRequest) (tts.SynthesisResult, error) {
	if req.Speed != 0 && req.Speed != 1 {
		return tts.SynthesisResult{}, fail(tts.ProviderErrorInput, errors.New("speech speed is not supported"))
	}
	name := p.voice
	if v := strings.TrimSpace(req.Voice); v != "" {
		name = v
	}
	voice, err := LoadVoice(p.modelsDir, name)
	if err != nil {
		return tts.SynthesisResult{}, fail(tts.ProviderErrorInput, err)
	}
	text := strings.TrimSpace(textclean.PrepareSpokenText(req.Text))
	if text == "" {
		return tts.SynthesisResult{}, fail(tts.ProviderErrorInput, errors.New("text is empty"))
	}
	samples, rate, err := p.speak(ctx, speechRequest{
		Model: "drama-3", Input: text, Seed: p.seed,
		VoiceRef: voiceRef{Type: "path", Path: voice.WAV()}, ReferenceText: voice.Transcript,
	})
	if err != nil {
		return tts.SynthesisResult{}, err
	}
	stream := audio.NewPCMStream(ctx)
	if err := stream.SetSampleRate(rate); err != nil {
		return tts.SynthesisResult{}, err
	}
	go func() { stream.CloseWithError(stream.Write(samples)) }()
	return tts.SynthesisResult{
		Stream: stream, SampleRate: rate,
		Provider: config.Drama3ProviderName, Model: audiocpp.Drama3File, Voice: voice.Name,
	}, nil
}

func (p *Provider) speak(ctx context.Context, body speechRequest) ([]float32, int, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base+"/v1/audio/speech", bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, 0, p.transportError(ctx, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, 0, p.transportError(ctx, err)
	}
	if resp.StatusCode != http.StatusOK {
		kind := tts.ProviderErrorWorker
		if resp.StatusCode < 500 {
			kind = tts.ProviderErrorInput
		}
		return nil, 0, fail(kind, fmt.Errorf("%s: %s", resp.Status, serverMessage(raw)))
	}
	if len(raw) > maxResponseBytes {
		return nil, 0, fail(tts.ProviderErrorMalformed, errors.New("the engine returned more audio than one segment can hold"))
	}
	samples, rate, err := decodeWAV(raw)
	if err != nil {
		return nil, 0, fail(tts.ProviderErrorMalformed, err)
	}
	return samples, rate, nil
}

func (p *Provider) transportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fail(tts.ProviderErrorCanceled, ctx.Err())
	}
	return fail(tts.ProviderErrorWorker, p.explain(err))
}

func fail(kind tts.ProviderErrorKind, err error) error {
	return &tts.ProviderError{Provider: config.Drama3ProviderName, Operation: "synthesize", Kind: kind, Err: err}
}

func serverMessage(raw []byte) string {
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &body) == nil && body.Error.Message != "" {
		return body.Error.Message
	}
	return strings.TrimSpace(string(raw[:min(len(raw), 500)]))
}

func decodeWAV(raw []byte) ([]float32, int, error) {
	format, err := wav.ReadWAVFormat(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, 0, err
	}
	if format.Channels != 1 {
		return nil, 0, fmt.Errorf("the engine returned %d channels, want 1", format.Channels)
	}
	if format.Frames() == 0 {
		return nil, 0, errors.New("the engine returned no audio")
	}
	pcm := raw[format.DataOffset : format.DataOffset+format.DataBytes]
	samples := make([]float32, format.Frames())
	for i := range samples {
		samples[i] = float32(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
	}
	return samples, format.SampleRate, nil
}
