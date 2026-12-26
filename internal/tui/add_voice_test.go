package tui

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	ansi "github.com/charmbracelet/x/ansi"

	"github.com/Obedience-Corp/obey-voice/internal/voicesample"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts/drama3"
)

// syntheticTalk is a tone in phrases with pauses, standing in for a reader.
func syntheticTalk(rate int, seconds float64) []float32 {
	out := make([]float32, int(seconds*float64(rate)))
	for i := range out {
		if t := float64(i) / float64(rate); math.Mod(t, 1) < 0.8 {
			out[i] = float32(0.3 * math.Sin(2*math.Pi*180*t))
		}
	}
	return out
}

func fakeAddVoiceDeps(heard string, heardErr error) addVoiceDeps {
	return addVoiceDeps{
		microphones: func(context.Context) ([]string, error) { return []string{"Desk Mic", "USB Recorder"}, nil },
		record: func(ctx context.Context, _ string, onBlock func([]float32)) (int, error) {
			onBlock(syntheticTalk(48000, 14))
			<-ctx.Done()
			return 48000, nil
		},
		recordComputer: func(context.Context, func([]float32)) (int, error) {
			return 0, errors.New("the computer's sound was not asked for")
		},
		readFile:   voicesample.ReadFile,
		transcribe: func(context.Context, *config.Config, voicesample.Sample) (string, error) { return heard, heardErr },
	}
}

func addVoicePersonas(t *testing.T, deps addVoiceDeps) personasModel {
	t.Helper()
	m := formScreenModel(t)
	m.cfg.ModelsDir = t.TempDir()
	m.cfg.TTSProvider = config.Drama3ProviderName
	m.width, m.height = 90, 36
	m.addVoice.deps = deps
	m.beginCreate()
	m.setFormRow(formRowVoice)
	return m
}

// press sends a key and runs what it starts, except the meter's timer.
func pressPersonas(t *testing.T, m personasModel, msg tea.Msg) personasModel {
	t.Helper()
	m, cmd := m.Update(msg)
	for _, out := range runNow(cmd) {
		m = pressPersonas(t, m, out)
	}
	return m
}

func runNow(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	got := make(chan tea.Msg, 1)
	go func() { got <- cmd() }()
	select {
	case msg := <-got:
		if batch, ok := msg.(tea.BatchMsg); ok {
			var out []tea.Msg
			for _, c := range batch {
				out = append(out, runNow(c)...)
			}
			return out
		}
		if isAddVoiceMsg(msg) {
			if _, tick := msg.(addVoiceTickMsg); !tick {
				return []tea.Msg{msg}
			}
		}
	case <-time.After(2 * time.Second):
	}
	return nil
}

func typed(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

var (
	keyEnterMsg   = tea.KeyMsg{Type: tea.KeyEnter}
	keyEscMsg     = tea.KeyMsg{Type: tea.KeyEsc}
	keyDownArrow  = tea.KeyMsg{Type: tea.KeyDown}
	keyRightArrow = tea.KeyMsg{Type: tea.KeyRight}
	keySpaceMsg   = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
)

func mustShow(t *testing.T, view string, want ...string) {
	t.Helper()
	plain := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(view), "│", " ")), " ")
	for _, w := range want {
		if !strings.Contains(plain, w) {
			t.Fatalf("screen does not show %q:\n%s", w, ansi.Strip(view))
		}
	}
}

func TestAddVoiceByRecording(t *testing.T) {
	script := voicesample.Scripts()[1]
	var device string
	deps := fakeAddVoiceDeps(strings.ToLower(script.Text), nil)
	record := deps.record
	started := make(chan struct{})
	deps.record = func(ctx context.Context, name string, onBlock func([]float32)) (int, error) {
		device = name
		return record(ctx, name, func(b []float32) { onBlock(b); close(started) })
	}
	m := addVoicePersonas(t, deps)
	mustShow(t, m.View(), "a: add a voice from a recording")
	m = pressPersonas(t, m, typed("a"))
	mustShow(t, m.View(), "Record it now", "Record computer sound", "Use a recording")
	m = pressPersonas(t, m, keyEnterMsg)
	m = pressPersonas(t, m, keyRightArrow)
	m = pressPersonas(t, m, keyDownArrow)
	m = pressPersonas(t, m, keyRightArrow)
	mustShow(t, m.View(), "Desk Mic", "Excited", "you have to hear this")

	m, cmd := m.Update(keyEnterMsg)
	results := make(chan []tea.Msg, 1)
	go func() { results <- runNow(cmd) }()
	<-started
	mustShow(t, m.View(), "Recording", "enter finish")
	m, _ = m.Update(keyEnterMsg)
	for _, msg := range <-results {
		m = pressPersonas(t, m, msg)
	}
	if device != "Desk Mic" {
		t.Errorf("recorded from %q", device)
	}
	mustShow(t, m.View(), "Check the words", "You read the script", "seconds of speech")

	m = pressPersonas(t, m, keyEnterMsg)
	m = pressPersonas(t, m, typed("Aunt Ann"))
	m = pressPersonas(t, m, keyEnterMsg)
	mustShow(t, m.View(), "Confirm that you may use this voice")
	if names := config.Drama3RegisteredVoiceNames(m.cfg.ModelsDir); len(names) != 0 {
		t.Fatalf("saved without permission: %v", names)
	}
	m = pressPersonas(t, m, keySpaceMsg)
	m = pressPersonas(t, m, keyEnterMsg)
	mustShow(t, m.View(), "Saved aunt-ann")
	m = pressPersonas(t, m, keyEnterMsg)
	if m.selectedVoice != "aunt-ann" || m.addVoice.active() {
		t.Fatalf("selected %q, open %v", m.selectedVoice, m.addVoice.active())
	}
	voice, err := drama3.LoadVoice(m.cfg.ModelsDir, "aunt-ann")
	if err != nil {
		t.Fatal(err)
	}
	if voice.Transcript != script.Text || !voice.Provenance.Consent || voice.Provenance.SourceFile != recordedInApp || voice.Seconds < 13 {
		t.Errorf("saved %+v", voice)
	}
	if _, rate, err := audio.ReadWAVFloat32(voice.WAV()); err != nil || rate != 48000 {
		t.Errorf("reference kept at %d Hz, %v", rate, err)
	}
}

func TestAddVoiceFromWhatTheComputerPlays(t *testing.T) {
	const heard = "This is a recording I made last year."
	deps := fakeAddVoiceDeps(heard, nil)
	deps.record = func(context.Context, string, func([]float32)) (int, error) {
		t.Error("the microphone was opened")
		return 0, errors.New("no microphone")
	}
	started := make(chan struct{})
	deps.recordComputer = func(ctx context.Context, onBlock func([]float32)) (int, error) {
		onBlock(make([]float32, 3*48000))
		onBlock(syntheticTalk(48000, 14))
		close(started)
		<-ctx.Done()
		return 48000, nil
	}
	m := addVoicePersonas(t, deps)
	for _, key := range []tea.Msg{typed("a"), keyDownArrow, keyEnterMsg} {
		m = pressPersonas(t, m, key)
	}
	mustShow(t, m.View(), "someone who said you may copy theirs", "The microphone stays off")

	m, cmd := m.Update(keyEnterMsg)
	results := make(chan []tea.Msg, 1)
	go func() { results <- runNow(cmd) }()
	<-started
	mustShow(t, m.View(), "Play the recording now")
	m, _ = m.Update(keyEnterMsg)
	for _, msg := range <-results {
		m = pressPersonas(t, m, msg)
	}
	mustShow(t, m.View(), "Check the words", "This is what was heard", heard, "14 seconds of speech")

	m = pressPersonas(t, m, keyEnterMsg)
	m = pressPersonas(t, m, typed("me"))
	m = pressPersonas(t, m, keyEnterMsg)
	mustShow(t, m.View(), "Confirm that you may use this voice")
	m = pressPersonas(t, m, keySpaceMsg)
	m = pressPersonas(t, m, keyEnterMsg)
	voice, err := drama3.LoadVoice(m.cfg.ModelsDir, "me")
	if err != nil {
		t.Fatal(err)
	}
	if voice.Transcript != heard || !voice.Provenance.Consent || voice.Provenance.SourceFile != recordedFromComputer {
		t.Errorf("saved %+v", voice)
	}
}

func TestAddVoiceSaysWhyTheComputersSoundWasNotRecorded(t *testing.T) {
	for name, tt := range map[string]struct {
		sound []float32
		err   error
		want  string
	}{
		"nothing played": {make([]float32, 480000), nil, "Nothing was playing"},
		"no sound sent":  {nil, nil, "Nothing was playing"},
		"not allowed":    {nil, audio.ErrSystemSoundNotAllowed, "Screen & System Audio Recording"},
	} {
		t.Run(name, func(t *testing.T) {
			deps := fakeAddVoiceDeps("", nil)
			deps.recordComputer = func(_ context.Context, on func([]float32)) (int, error) {
				if tt.sound != nil {
					on(tt.sound)
				}
				return 48000, tt.err
			}
			m := addVoicePersonas(t, deps)
			for _, key := range []tea.Msg{typed("a"), keyDownArrow, keyEnterMsg, keyEnterMsg} {
				m = pressPersonas(t, m, key)
			}
			mustShow(t, m.View(), tt.want, "enter start recording")
		})
	}
}

func TestAddVoiceFromAFileInSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "my voice.wav")
	if err := audio.WriteWAVFloat32(path, 44100, syntheticTalk(44100, 12)); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{TTSProvider: config.Drama3ProviderName, ModelsDir: t.TempDir()}
	m := newSettings(cfg, nil)
	m.saveConfig = func(string, any) error { return nil }
	m.addVoice.deps = fakeAddVoiceDeps("What was herd.", nil)
	m.resize(100, 36)
	m.section = sectionVoice
	press := func(msg tea.Msg) {
		t.Helper()
		var cmd tea.Cmd
		m, cmd = m.Update(msg)
		for _, out := range runNow(cmd) {
			m, _ = m.Update(out)
		}
	}
	rows := m.addVoiceRows()
	if len(rows) != 1 {
		t.Fatal("Settings has no Add a voice row")
	}
	for _, out := range runNow(rows[0].run(&m)) {
		press(out)
	}
	press(keyDownArrow)
	press(keyDownArrow)
	press(keyEnterMsg)
	press(typed("/nowhere/at/all.wav"))
	press(keyEnterMsg)
	mustShow(t, m.View(), "No file at /nowhere/at/all.wav")
	m.addVoice.path.SetValue(strings.ReplaceAll(path, " ", `\ `))
	press(keyEnterMsg)
	mustShow(t, m.View(), "This is what was heard", "What was herd.")
	for range 5 {
		press(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	press(typed("heard."))
	press(keyEnterMsg)
	press(typed("ann"))
	press(keyDownArrow)
	press(keySpaceMsg)
	press(keyEnterMsg)
	press(keyEnterMsg)
	if cfg.Drama3Voice != "ann" || len(m.voiceItems) != 1 {
		t.Fatalf("voice %q, list %v", cfg.Drama3Voice, m.voiceItems)
	}
	voice, err := drama3.LoadVoice(cfg.ModelsDir, "ann")
	if err != nil || voice.Transcript != "What was heard." || voice.Provenance.SourceFile != "my voice.wav" || voice.Provenance.SourceSHA256 == "" {
		t.Errorf("saved %+v, %v", voice, err)
	}
}

func TestAddVoiceSaysWhatWentWrong(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*addVoiceDeps)
		want   string
	}{
		"no microphone": {func(d *addVoiceDeps) {
			d.record = func(context.Context, string, func([]float32)) (int, error) { return 0, errors.New("no such device") }
		}, "Could not record: no such device"},
		"nothing heard": {func(d *addVoiceDeps) {
			d.record = func(_ context.Context, _ string, on func([]float32)) (int, error) {
				on(make([]float32, 480000))
				return 48000, nil
			}
		}, "No sound was recorded"},
		"read something else": {func(d *addVoiceDeps) {
			d.record = func(_ context.Context, _ string, on func([]float32)) (int, error) {
				on(syntheticTalk(48000, 12))
				return 48000, nil
			}
		}, "does not match the script"},
		"no recogniser": {func(d *addVoiceDeps) {
			d.record = func(_ context.Context, _ string, on func([]float32)) (int, error) {
				on(syntheticTalk(48000, 12))
				return 48000, nil
			}
			d.transcribe = func(context.Context, *config.Config, voicesample.Sample) (string, error) {
				return "", voicesample.ErrNoRecogniser
			}
		}, "Could not check the words"},
	} {
		t.Run(name, func(t *testing.T) {
			deps := fakeAddVoiceDeps("Something else entirely.", nil)
			tt.change(&deps)
			m := addVoicePersonas(t, deps)
			for _, key := range []tea.Msg{typed("a"), keyEnterMsg, keyEnterMsg} {
				m = pressPersonas(t, m, key)
			}
			mustShow(t, m.View(), tt.want)
		})
	}
}

func TestAddVoiceEscStopsTheMicrophoneAndDropsTheTake(t *testing.T) {
	stopped := make(chan struct{})
	deps := fakeAddVoiceDeps("", nil)
	deps.record = func(ctx context.Context, _ string, on func([]float32)) (int, error) {
		on(syntheticTalk(48000, 12))
		<-ctx.Done()
		close(stopped)
		return 48000, nil
	}
	m := addVoicePersonas(t, deps)
	m = pressPersonas(t, m, typed("a"))
	m = pressPersonas(t, m, keyEnterMsg)
	m, cmd := m.Update(keyEnterMsg)
	results := make(chan []tea.Msg, 1)
	go func() { results <- runNow(cmd) }()
	m, _ = m.Update(keyEscMsg)
	<-stopped
	for _, msg := range <-results {
		m = pressPersonas(t, m, msg)
	}
	mustShow(t, m.View(), "enter start recording")
}

// hissyTalk is syntheticTalk recorded beside a fan.
func hissyTalk(rate int, seconds float64) []float32 {
	out := syntheticTalk(rate, seconds)
	noise := rand.New(rand.NewPCG(1, 2))
	for i := range out {
		out[i] += float32(0.01 * noise.NormFloat64())
	}
	return out
}

func TestAddVoiceComparesTheCleanedRecordingWithTheOriginal(t *testing.T) {
	for name, tt := range map[string]struct {
		original bool
		played   string
	}{
		"cleaned":  {false, "the cleaned recording"},
		"original": {true, "the original recording"},
	} {
		t.Run(name, func(t *testing.T) {
			deps := fakeAddVoiceDeps("Something.", nil)
			deps.record = func(_ context.Context, _ string, on func([]float32)) (int, error) {
				on(hissyTalk(48000, 12))
				return 48000, nil
			}
			m := addVoicePersonas(t, deps)
			player := newFakePreviewPlayer()
			player.queueDone(make(chan audio.PlaybackResult))
			m.preview.newPreviewPlayer = func() audio.Engine { return player }
			for _, key := range []tea.Msg{typed("a"), keyEnterMsg, keyEnterMsg} {
				m = pressPersonas(t, m, key)
			}
			mustShow(t, m.View(), "Background noise removed", "Cleaned", "Original", "p hear it")
			sample := m.addVoice.sample
			want := sample.Samples
			if tt.original {
				m = pressPersonas(t, m, keyDownArrow)
				want = sample.Uncleaned
			}
			m, cmd := m.Update(typed("p"))
			go cmd()
			<-player.playStarted
			if m.preview.previewing != tt.played {
				t.Errorf("playing %q", m.preview.previewing)
			}
			m = pressPersonas(t, m, keyEnterMsg)
			if m.preview.previewing != "" {
				t.Error("still playing after the choice")
			}
			mustShow(t, m.View(), "Check the words")
			for _, key := range []tea.Msg{keyEnterMsg, typed("ann"), keyDownArrow, keySpaceMsg, keyEnterMsg} {
				m = pressPersonas(t, m, key)
			}
			voice, err := drama3.LoadVoice(m.cfg.ModelsDir, "ann")
			if err != nil {
				t.Fatal(err)
			}
			if voice.Provenance.NoiseRemoved == tt.original {
				t.Errorf("saved %+v", voice.Provenance)
			}
			got, _, err := audio.ReadWAVFloat32(voice.WAV())
			if err != nil || len(got) != len(want) {
				t.Fatalf("saved %d samples of %d, %v", len(got), len(want), err)
			}
			for i := range got {
				if math.Abs(float64(got[i]-want[i])) > 1e-3 {
					t.Fatalf("saved the other recording: sample %d is %f, not %f", i, got[i], want[i])
				}
			}
		})
	}
}

func TestAddVoiceIsOnlyOfferedForDrama3(t *testing.T) {
	m := addVoicePersonas(t, fakeAddVoiceDeps("", nil))
	m.cfg.TTSProvider = "kokoro"
	if m.canAddVoice() {
		t.Error("offered for kokoro")
	}
	m = pressPersonas(t, m, typed("a"))
	if m.addVoice.active() {
		t.Error("opened for kokoro")
	}
	if rows := (settingsModel{cfg: m.cfg}).addVoiceRows(); rows != nil {
		t.Error("Settings offers it for kokoro")
	}
}

func TestAddVoiceFitsASmallTerminal(t *testing.T) {
	m := addVoicePersonas(t, fakeAddVoiceDeps("", nil))
	m.width, m.height = 80, 24
	m = pressPersonas(t, m, typed("a"))
	m = pressPersonas(t, m, keyEnterMsg)
	if n := strings.Count(m.View(), "\n") + 1; n > 24 {
		t.Errorf("the script screen needs %d lines", n)
	}
}

func TestAddVoiceNeverReplacesAnExistingVoice(t *testing.T) {
	m := addVoicePersonas(t, fakeAddVoiceDeps("", nil))
	old := drama3.Voice{Name: "ann", Transcript: "The first one."}
	if _, err := drama3.SaveVoice(m.cfg.ModelsDir, old, syntheticTalk(48000, 6), 48000, false); err != nil {
		t.Fatal(err)
	}
	m = pressPersonas(t, m, typed("a"))
	m.addVoice.receiveCheck(addVoiceCheckedMsg{sample: voicesample.Sample{Samples: syntheticTalk(48000, 12), Rate: 48000}, words: "The second one."})
	for _, key := range []tea.Msg{keyEnterMsg, typed("Ann"), keyDownArrow, keySpaceMsg, keyEnterMsg} {
		m = pressPersonas(t, m, key)
	}
	mustShow(t, m.View(), "There is already a voice called ann")
	if v, err := drama3.LoadVoice(m.cfg.ModelsDir, "ann"); err != nil || v.Transcript != "The first one." {
		t.Errorf("the existing voice is now %+v, %v", v, err)
	}
}
