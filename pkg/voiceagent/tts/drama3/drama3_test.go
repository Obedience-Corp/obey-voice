package drama3

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

const refRate = 24000

func save(t *testing.T, dir, name, transcript string, seconds float64, overwrite bool) (Voice, error) {
	t.Helper()
	return SaveVoice(dir, Voice{Name: name, Transcript: transcript}, make([]float32, int(seconds*refRate)), refRate, overwrite)
}

func provider(t *testing.T, handler http.HandlerFunc) *Provider {
	t.Helper()
	dir := t.TempDir()
	if _, err := save(t, dir, "narrator", "Hello there.", 2, false); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	slot := make(chan struct{}, 1)
	return &Provider{modelsDir: dir, voice: "narrator", seed: 7, base: srv.URL, client: srv.Client(),
		explain: func(err error) error { return err }, running: func() bool { return true },
		turn: func(ctx context.Context, _ bool) (context.Context, func(), error) {
			select {
			case slot <- struct{}{}:
				return ctx, func() { <-slot }, nil
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		}}
}

func TestSynthesizeSendsVoiceSeedAndCues(t *testing.T) {
	var got speechRequest
	body := make([]byte, 2*sampleRate)
	p := provider(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		_, _ = w.Write(body)
	})
	result, err := p.SynthesizeRequest(t.Context(), tts.SynthesisRequest{Text: "[sighs] Fine."})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for frame := range result.Stream.Frames() {
		n += len(frame)
	}
	if err := result.Stream.Err(); err != nil || n != 44100 || result.SampleRate != 44100 {
		t.Fatalf("got %d samples at %d Hz, err %v", n, result.SampleRate, err)
	}
	if got.Input != "[sighs] Fine." || got.Seed != 7 || got.ReferenceText != "Hello there." ||
		!strings.HasSuffix(got.VoiceRef.Path, filepath.Join("narrator", voiceWAVFile)) {
		t.Errorf("request = %+v", got)
	}
}

func TestSynthesizeFailuresAreErrorsNotShortAudio(t *testing.T) {
	good := make([]byte, 8820)
	for name, tt := range map[string]struct {
		status int
		body   []byte
		req    tts.SynthesisRequest
		kind   tts.ProviderErrorKind
		text   string
	}{
		"engine error":  {500, []byte(`{"error":{"message":"out of memory"}}`), tts.SynthesisRequest{Text: "Hi."}, tts.ProviderErrorWorker, "out of memory"},
		"bad request":   {400, []byte(`{"error":{"message":"bad ref"}}`), tts.SynthesisRequest{Text: "Hi."}, tts.ProviderErrorInput, "bad ref"},
		"half sample":   {200, good[1:], tts.SynthesisRequest{Text: "Hi."}, tts.ProviderErrorMalformed, "middle of a sample"},
		"no audio":      {200, nil, tts.SynthesisRequest{Text: "Hi."}, tts.ProviderErrorMalformed, "no audio"},
		"unknown voice": {200, good, tts.SynthesisRequest{Text: "Hi.", Voice: "nobody"}, tts.ProviderErrorInput, "nobody"},
		"speed":         {200, good, tts.SynthesisRequest{Text: "Hi.", Speed: 1.2}, tts.ProviderErrorInput, "speed"},
		"no text":       {200, good, tts.SynthesisRequest{Text: " "}, tts.ProviderErrorInput, "empty"},
	} {
		t.Run(name, func(t *testing.T) {
			p := provider(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write(tt.body)
			})
			_, err := p.SynthesizeRequest(t.Context(), tt.req)
			if !tts.IsProviderErrorKind(err, tt.kind) || !strings.Contains(err.Error(), tt.text) {
				t.Errorf("error = %v, want kind %s mentioning %q", err, tt.kind, tt.text)
			}
		})
	}
}

func TestNarrationCutShortIsAnError(t *testing.T) {
	p := provider(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, 100))
		_ = http.NewResponseController(w).Flush()
		panic(http.ErrAbortHandler)
	})
	if _, err := p.Synthesize(t.Context(), "Hi."); !tts.IsProviderErrorKind(err, tts.ProviderErrorWorker) {
		t.Errorf("error = %v, want a worker error", err)
	}
}

func TestVoiceStore(t *testing.T) {
	dir := t.TempDir()
	if _, err := save(t, dir, "ann", "First  words.", 2, false); err != nil {
		t.Fatal(err)
	}
	for name, try := range map[string]func() error{
		"no overwrite":  func() error { _, err := save(t, dir, "ann", "Second.", 2, false); return err },
		"too short":     func() error { _, err := save(t, dir, "ann", "Second.", 0.5, true); return err },
		"too long":      func() error { _, err := save(t, dir, "ann", "Second.", 61, true); return err },
		"no transcript": func() error { _, err := save(t, dir, "ann", " ", 2, true); return err },
		"path name":     func() error { _, err := save(t, dir, "../ann", "Second.", 2, true); return err },
	} {
		if try() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if v, err := LoadVoice(dir, "ann"); err != nil || v.Transcript != "First words." {
		t.Fatalf("after refused changes: %+v, %v", v, err)
	}
	if _, err := save(t, dir, "ann", "Second.", 3, true); err != nil {
		t.Fatal(err)
	}
	voices, err := ListVoices(dir)
	if err != nil || len(voices) != 1 || voices[0].Transcript != "Second." || voices[0].Seconds != 3 {
		t.Fatalf("after replacing: %+v, %v", voices, err)
	}
	entries, _ := os.ReadDir(config.Drama3VoicesDir(dir))
	if len(entries) != 1 {
		t.Errorf("store holds %d entries, want only the voice", len(entries))
	}
	if err := RemoveVoice(dir, "ann"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveVoice(dir, "ann"); !errors.Is(err, ErrVoiceNotFound) {
		t.Errorf("second remove = %v, want ErrVoiceNotFound", err)
	}
}
