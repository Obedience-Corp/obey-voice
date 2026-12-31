// Package drama3 speaks through Fish Audio's Drama 3, run by the native
// audio.cpp engine. The model performs inline cues such as [sighs] and
// [laughs]. New is for narration written to a file, NewChat for conversations.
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
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audiocpp"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/textclean"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// maxResponseBytes bounds one segment's audio: over an hour of 44.1 kHz mono.
const maxResponseBytes = 512 << 20

// Provider speaks through the audio.cpp engine all of Obey Voice shares.
type Provider struct {
	modelsDir string
	voice     string
	keep      time.Duration // how long the engine outlasts the conversation
	seed      int64
	base      string
	client    *http.Client
	explain   func(error) error
	running   func() bool
	// turn waits for the engine to be free.
	turn  func(ctx context.Context, live bool) (context.Context, func(), error)
	close func()
	// load is set while the engine starts behind the conversation. What it
	// fills in above and below is only read once it is over.
	load *load
	// live providers speak in a conversation, others make narration.
	live bool
	// offloaded engines make speech slower than it plays.
	offloaded bool
	yields    bool
}

// New is for narration. It loads the configured voice, then joins the engine.
// The voice comes first so a wrong name is reported before 25 GB are read. ctx
// bounds startup.
func New(ctx context.Context, cfg *config.Config, seed int64) (*Provider, func(), error) {
	p, err := join(ctx, cfg, 0)
	if err != nil {
		return nil, nil, err
	}
	p.seed = seed
	return p, p.close, nil
}

func join(ctx context.Context, cfg *config.Config, keep time.Duration) (*Provider, error) {
	modelsDir, voice, err := configuredVoice(cfg)
	if err != nil {
		return nil, err
	}
	p := &Provider{modelsDir: modelsDir, voice: voice, keep: keep}
	if err := p.connect(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Provider) connect(ctx context.Context) error {
	server, err := audiocpp.JoinDrama3(ctx, p.modelsDir, p.keep)
	if err != nil {
		return fail(tts.ProviderErrorUnavailable, err)
	}
	p.base, p.client = audiocpp.BaseURL, server.Client
	p.explain, p.running, p.turn = server.Explain, server.Running, server.Turn
	p.close, p.offloaded = server.Close, server.Offloaded
	return nil
}

func configuredVoice(cfg *config.Config) (modelsDir, voice string, err error) {
	modelsDir = config.ModelsDirFrom(cfg)
	voice = config.TTSVoiceFor(cfg, config.Drama3ProviderName)
	if voice == "" {
		return "", "", errors.New("drama-3 needs a voice: register a recording with `obey-voice voices register NAME --provider drama-3 --wav FILE --text \"what it says\" --consent`, then choose NAME for the persona or pass --voice NAME")
	}
	_, err = LoadVoice(modelsDir, voice)
	return modelsDir, voice, err
}

// Available reports whether the engine is still running.
func (p *Provider) Available() bool { return p.loaded() && p.running() }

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
	Format        string   `json:"response_format"`
	StreamFormat  string   `json:"stream_format"`
}

type voiceRef struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

// SynthesizeRequest speaks one segment. For narration it generates the whole
// segment before returning, so a failure is an error here rather than audio
// that stops early; in a conversation the audio streams as it is made.
func (p *Provider) SynthesizeRequest(ctx context.Context, req tts.SynthesisRequest) (tts.SynthesisResult, error) {
	if req.Speed != 0 && req.Speed != 1 {
		return tts.SynthesisResult{}, fail(tts.ProviderErrorInput, errors.New("speech speed is not supported"))
	}
	if err := p.wait(ctx); err != nil {
		return tts.SynthesisResult{}, err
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
	body := speechRequest{
		Model: "drama-3", Input: text, Seed: p.seed,
		VoiceRef: voiceRef{Type: "path", Path: voice.WAV()}, ReferenceText: voice.Transcript,
		Format: "pcm", StreamFormat: "audio",
	}
	stream := audio.NewPCMStream(ctx)
	if err := stream.SetSampleRate(sampleRate); err != nil {
		return tts.SynthesisResult{}, err
	}
	if p.live {
		// Slower than playback, a sentence has to be complete before it starts.
		stream.SetIncremental(!p.offloaded)
		go func() { stream.CloseWithError(p.streamInto(ctx, stream, body)) }()
	} else {
		samples, err := p.speak(ctx, body)
		if err != nil {
			return tts.SynthesisResult{}, err
		}
		go func() { stream.CloseWithError(stream.Write(samples)) }()
	}
	return tts.SynthesisResult{
		Stream: stream, SampleRate: sampleRate,
		Provider: config.Drama3ProviderName, Model: audiocpp.Drama3File, Voice: voice.Name,
	}, nil
}

// post sends one request and returns the body of a successful answer.
func (p *Provider) post(ctx context.Context, body speechRequest) (io.ReadCloser, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base+"/v1/audio/speech", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, p.transportError(ctx, err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, p.transportError(ctx, err)
	}
	kind := tts.ProviderErrorWorker
	if resp.StatusCode < 500 {
		kind = tts.ProviderErrorInput
	}
	return nil, fail(kind, fmt.Errorf("%s: %s", resp.Status, serverMessage(raw)))
}

// speak makes one whole segment, starting it again when a conversation needed
// the engine in the middle.
func (p *Provider) speak(ctx context.Context, body speechRequest) ([]float32, error) {
	for {
		turn, done, err := p.turn(ctx, false)
		if err != nil {
			return nil, p.transportError(ctx, err)
		}
		samples, err := p.collect(turn, body)
		yielded := audiocpp.Yielded(turn)
		done()
		if err == nil || !yielded || ctx.Err() != nil {
			return samples, err
		}
	}
}

func (p *Provider) collect(ctx context.Context, body speechRequest) ([]float32, error) {
	answer, err := p.post(ctx, body)
	if err != nil {
		return nil, err
	}
	defer answer.Close()
	raw, err := io.ReadAll(io.LimitReader(answer, maxResponseBytes+1))
	switch {
	case err != nil:
		return nil, p.transportError(ctx, err)
	case len(raw) > maxResponseBytes:
		return nil, fail(tts.ProviderErrorMalformed, errors.New("the engine returned more audio than one segment can hold"))
	case len(raw) == 0:
		return nil, fail(tts.ProviderErrorMalformed, errNoAudio)
	case len(raw)%2 != 0:
		return nil, fail(tts.ProviderErrorMalformed, errHalfSample)
	}
	return pcm16(raw), nil
}

var (
	errNoAudio    = errors.New("the engine returned no audio")
	errHalfSample = errors.New("the engine's audio ended in the middle of a sample")
)

func pcm16(raw []byte) []float32 {
	samples := make([]float32, len(raw)/2)
	for i := range samples {
		samples[i] = float32(int16(binary.LittleEndian.Uint16(raw[2*i:]))) / 32768
	}
	return samples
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
