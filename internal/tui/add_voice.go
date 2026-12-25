package tui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/voicesample"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts/drama3"
)

type addVoiceStep int

const (
	addVoiceClosed addVoiceStep = iota
	addVoiceSource
	addVoiceReady
	addVoiceRecording
	addVoiceFile
	addVoiceChecking
	addVoiceNoise
	addVoiceWords
	addVoiceName
	addVoiceSaved
)

const (
	// addVoiceMaxRecording leaves room for a slow reader; the sample itself is
	// cut to voicesample.MaxSeconds.
	addVoiceMaxRecording = 60 * time.Second
	addVoiceTick         = 100 * time.Millisecond
	systemMicrophone     = "System default"
	recordedInApp        = "recorded in Obey Voice"
	recordedFromComputer = "recorded from the sound a computer played"
)

// The rows of the first step.
const (
	addVoiceFromMicrophone = iota
	addVoiceFromComputer
	addVoiceFromFile
	addVoiceSources
)

// addVoiceSeq numbers steps across screens, so a late answer from a closed or
// restarted one is dropped.
var addVoiceSeq atomic.Int64

// addVoiceDeps are the parts that touch hardware, models or disk.
type addVoiceDeps struct {
	microphones    func(context.Context) ([]string, error)
	record         func(ctx context.Context, device string, onBlock func([]float32)) (int, error)
	recordComputer func(ctx context.Context, onBlock func([]float32)) (int, error)
	readFile       func(context.Context, string) ([]float32, int, error)
	transcribe     func(context.Context, *config.Config, voicesample.Sample) (string, error)
}

func defaultAddVoiceDeps() addVoiceDeps {
	return addVoiceDeps{
		microphones:    func(ctx context.Context) ([]string, error) { return audio.NewDeviceChecker().CaptureDevices(ctx) },
		record:         audio.RecordMono,
		recordComputer: audio.RecordSystemSound,
		readFile:       voicesample.ReadFile,
		transcribe:     voicesample.Transcribe,
	}
}

// addVoiceModel walks someone through giving Drama 3 a new voice: record or
// choose a file, check it, confirm the words, name it. Personas and Settings
// each open one. The zero value is closed.
type addVoiceModel struct {
	deps   addVoiceDeps
	cfg    *config.Config
	step   addVoiceStep
	seq    int64
	cancel context.CancelFunc

	cursor int
	mics   []string
	mic    int
	script int
	take   *addVoiceTake

	path  textinput.Model
	words textarea.Model
	name  textinput.Model

	sample     voicesample.Sample
	provenance tts.Audio8VoiceProvenance
	fromFile   bool
	// fromComputer records what the computer plays, which has no script.
	fromComputer bool
	wordsNote    string
	consent      bool
	saved        string
	// problem is why the last action did not work, shown in the box.
	problem string
}

// addVoiceResult is what the screen that opened the flow should do next.
type addVoiceResult struct {
	closed bool
	// use is the voice to select; preview is one to play.
	use, preview string
	// play is a recording to hear as it is.
	play        *voiceClip
	stopPreview bool
}

// addVoiceTake is a recording in progress. The audio thread fills it.
type addVoiceTake struct {
	mu      sync.Mutex
	samples []float32
	peak    float64
	started time.Time
}

func (t *addVoiceTake) add(block []float32) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.samples = append(t.samples, block...)
	for _, v := range block {
		t.peak = max(t.peak, math.Abs(float64(v)))
	}
}

// level is the loudest sound since the last call, from 0 to 1 on a scale that
// puts ordinary speech in the middle.
func (t *addVoiceTake) level() float64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	peak := t.peak
	t.peak = 0
	return min(max((20*math.Log10(peak+1e-6)+50)/50, 0), 1)
}

type (
	addVoiceMicsMsg struct {
		seq  int64
		mics []string
	}
	addVoiceTickMsg     struct{ seq int64 }
	addVoiceRecordedMsg struct {
		seq  int64
		rate int
		err  error
	}
	addVoiceCheckedMsg struct {
		seq        int64
		sample     voicesample.Sample
		provenance tts.Audio8VoiceProvenance
		words      string
		note       string
		err        error
	}
)

func (m addVoiceModel) active() bool { return m.step != addVoiceClosed }

func isAddVoiceMsg(msg tea.Msg) bool {
	switch msg.(type) {
	case addVoiceMicsMsg, addVoiceTickMsg, addVoiceRecordedMsg, addVoiceCheckedMsg:
		return true
	}
	return false
}

func (m *addVoiceModel) open(cfg *config.Config) tea.Cmd {
	m.stop()
	deps := m.deps
	if deps.record == nil {
		deps = defaultAddVoiceDeps()
	}
	*m = addVoiceModel{deps: deps, cfg: cfg, step: addVoiceSource}
	m.path = textinput.New()
	m.path.Placeholder = "~/Downloads/me.wav, or drag the file here"
	m.path.Prompt = "› "
	m.name = textinput.New()
	m.name.Placeholder = "ann"
	m.name.CharLimit = 64
	m.name.Prompt = ""
	m.words = textarea.New()
	m.words.ShowLineNumbers = false
	m.words.Prompt = ""
	m.words.CharLimit = 0
	m.words.SetHeight(6)
	m.words.FocusedStyle.CursorLine = normalStyle
	m.words.FocusedStyle.Text = normalStyle

	m.seq = addVoiceSeq.Add(1)
	seq, list := m.seq, deps.microphones
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		mics, _ := list(ctx)
		return addVoiceMicsMsg{seq: seq, mics: mics}
	}
}

// stop ends a recording or a check, and retires its answer.
func (m *addVoiceModel) stop() {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.seq = addVoiceSeq.Add(1)
}

func (m *addVoiceModel) close() {
	m.stop()
	m.step, m.take = addVoiceClosed, nil
	m.sample = voicesample.Sample{}
}

func (m addVoiceModel) microphones() []string {
	return append([]string{systemMicrophone}, m.mics...)
}

func (m addVoiceModel) microphone() string {
	if m.mic == 0 {
		return ""
	}
	return m.microphones()[m.mic]
}

func (m addVoiceModel) reading() voicesample.Script { return voicesample.Scripts()[m.script] }

func (m addVoiceModel) Update(msg tea.Msg) (addVoiceModel, tea.Cmd, addVoiceResult) {
	switch msg := msg.(type) {
	case addVoiceMicsMsg:
		if m.active() && m.mics == nil {
			m.mics = msg.mics
			if m.cfg != nil {
				for i, name := range m.microphones() {
					if name == m.cfg.InputDevice {
						m.mic = i
					}
				}
			}
		}
	case addVoiceTickMsg:
		if msg.seq != m.seq || m.step != addVoiceRecording {
			break
		}
		if time.Since(m.take.started) >= addVoiceMaxRecording {
			m.cancel()
			break
		}
		return m, addVoiceTickCmd(m.seq), addVoiceResult{}
	case addVoiceRecordedMsg:
		if msg.seq != m.seq {
			break
		}
		if msg.err != nil {
			m.step, m.problem = addVoiceReady, "Could not record: "+msg.err.Error()
			break
		}
		m.take.mu.Lock()
		samples := m.take.samples
		m.take.mu.Unlock()
		m.take = nil
		script, source := m.reading().Text, recordedInApp
		if m.fromComputer {
			script, source = "", recordedFromComputer
		}
		return m, m.check(func(context.Context) ([]float32, int, tts.Audio8VoiceProvenance, error) {
			return samples, msg.rate, tts.Audio8VoiceProvenance{SourceFile: source}, nil
		}, script), addVoiceResult{}
	case addVoiceCheckedMsg:
		if msg.seq == m.seq {
			m.receiveCheck(msg)
		}
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil, addVoiceResult{}
}

func addVoiceTickCmd(seq int64) tea.Cmd {
	return tea.Tick(addVoiceTick, func(time.Time) tea.Msg { return addVoiceTickMsg{seq: seq} })
}

func (m *addVoiceModel) startRecording() tea.Cmd {
	m.stop()
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel, m.problem = cancel, ""
	m.step, m.fromFile = addVoiceRecording, false
	m.take = &addVoiceTake{started: time.Now()}
	seq, take, record, device := m.seq, m.take, m.deps.record, m.microphone()
	if m.fromComputer {
		computer := m.deps.recordComputer
		record = func(ctx context.Context, _ string, on func([]float32)) (int, error) { return computer(ctx, on) }
	}
	return tea.Batch(addVoiceTickCmd(seq), func() tea.Msg {
		rate, err := record(ctx, device, take.add)
		return addVoiceRecordedMsg{seq: seq, rate: rate, err: err}
	})
}

// check prepares a recording and writes down its words off the update loop.
func (m *addVoiceModel) check(read func(context.Context) ([]float32, int, tts.Audio8VoiceProvenance, error), script string) tea.Cmd {
	m.stop()
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel, m.problem, m.step = cancel, "", addVoiceChecking
	seq, transcribe := m.seq, m.deps.transcribe
	cfg := config.Config{}
	if m.cfg != nil {
		cfg = *m.cfg
	}
	return func() tea.Msg {
		out := addVoiceCheckedMsg{seq: seq}
		samples, rate, provenance, err := read(ctx)
		if err != nil {
			out.err = err
			return out
		}
		if out.sample, out.err = voicesample.Prepare(samples, rate); out.err != nil {
			return out
		}
		provenance.Kind = tts.Audio8VoiceRecorded
		provenance.SourceSampleRate = rate
		provenance.SourceSeconds = float64(len(samples)) / float64(rate)
		out.provenance = provenance
		heard, err := transcribe(ctx, &cfg, out.sample)
		heard = strings.Join(strings.Fields(heard), " ")
		switch {
		case script != "" && (err != nil || heard == ""):
			out.words, out.note = script, "Could not check the words. Change these if you said anything differently."
		case script != "" && voicesample.Matches(script, heard):
			out.words, out.note = script, "You read the script. Change these only if you said something differently."
		case script != "":
			out.words, out.note = heard, "This is what was heard. It does not match the script, so correct any mistakes."
		case errors.Is(err, voicesample.ErrNoRecogniser):
			out.note = "Speech recognition is not installed. Type exactly what is said."
		case err != nil || heard == "":
			out.note = "Could not make out the words. Type exactly what is said."
		default:
			out.words, out.note = heard, "This is what was heard. Correct any mistakes: the copy depends on it."
		}
		return out
	}
}

func (m *addVoiceModel) receiveCheck(msg addVoiceCheckedMsg) {
	m.cancel = nil
	if msg.err != nil {
		m.problem = sentence(msg.err.Error())
		if m.fromComputer {
			m.problem = computerSoundProblem(msg.err)
		}
		if m.fromFile {
			m.step = addVoiceFile
			m.path.Focus()
		} else {
			m.step = addVoiceReady
		}
		return
	}
	m.sample, m.provenance, m.wordsNote = msg.sample, msg.provenance, msg.note
	m.words.SetValue(msg.words)
	if m.sample.Uncleaned != nil {
		m.step, m.cursor = addVoiceNoise, 0
		return
	}
	m.words.Focus()
	m.step = addVoiceWords
}

// computerSoundProblem words a refusal for sound no microphone picked up.
func computerSoundProblem(err error) string {
	switch {
	case errors.Is(err, voicesample.ErrSilent):
		return "Nothing was playing, or this computer is muted. Press enter here first, then play the recording."
	case errors.Is(err, voicesample.ErrTooQuiet):
		return "The recording is too quiet: turn up this computer, or the app that plays it."
	case errors.Is(err, voicesample.ErrTooNoisy):
		return "The background is almost as loud as the voice: choose a part with only the voice."
	}
	return sentence(err.Error())
}

// noiseKey chooses between the cleaned recording and the one that was made.
func (m addVoiceModel) noiseKey(key string) (addVoiceModel, tea.Cmd, addVoiceResult) {
	switch key {
	case "esc":
		m.step, m.cursor, m.problem = addVoiceSource, 0, ""
		return m, nil, addVoiceResult{stopPreview: true}
	case "up", "down", "tab", "shift+tab", "j", "k":
		m.cursor = 1 - m.cursor
	case "p", " ":
		clip := &voiceClip{name: "the cleaned recording", samples: m.sample.Samples, rate: m.sample.Rate}
		if m.cursor == 1 {
			clip.name, clip.samples = "the original recording", m.sample.Uncleaned
		}
		return m, nil, addVoiceResult{play: clip}
	case "enter":
		m.provenance.NoiseRemoved = m.cursor == 0
		if m.cursor == 1 {
			m.sample.Samples = m.sample.Uncleaned
			m.sample.Warnings = append(m.sample.Warnings, "Background noise: the copy may include it.")
		}
		m.sample.Uncleaned = nil
		m.step = addVoiceWords
		return m, m.words.Focus(), addVoiceResult{stopPreview: true}
	}
	return m, nil, addVoiceResult{}
}

func sentence(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (m addVoiceModel) key(msg tea.KeyMsg) (addVoiceModel, tea.Cmd, addVoiceResult) {
	key := msg.String()
	var cmd tea.Cmd
	switch m.step {
	case addVoiceSource:
		switch key {
		case "esc":
			m.close()
			return m, nil, addVoiceResult{closed: true}
		case "up", "shift+tab", "k":
			m.cursor = (m.cursor + addVoiceSources - 1) % addVoiceSources
		case "down", "tab", "j":
			m.cursor = (m.cursor + 1) % addVoiceSources
		case "enter":
			m.problem = ""
			m.fromComputer = m.cursor == addVoiceFromComputer
			if m.cursor != addVoiceFromFile {
				m.step, m.cursor = addVoiceReady, 0
				break
			}
			m.step, m.fromFile = addVoiceFile, true
			cmd = m.path.Focus()
		}
	case addVoiceReady:
		switch key {
		case "esc":
			m.step, m.cursor, m.problem = addVoiceSource, 0, ""
		case "up", "down", "tab", "shift+tab", "j", "k":
			m.cursor = 1 - m.cursor
		case "left", "right", "h", "l":
			if m.fromComputer {
				break
			}
			delta := 1
			if key == "left" || key == "h" {
				delta = -1
			}
			if m.cursor == 0 {
				n := len(m.microphones())
				m.mic = (m.mic + delta + n) % n
			} else {
				n := len(voicesample.Scripts())
				m.script = (m.script + delta + n) % n
			}
		case "enter", " ":
			cmd = m.startRecording()
		}
	case addVoiceRecording:
		switch key {
		case "esc":
			m.stop()
			m.step, m.take = addVoiceReady, nil
		case "enter", " ":
			m.cancel()
		}
	case addVoiceFile:
		switch key {
		case "esc":
			m.path.Blur()
			m.step, m.problem = addVoiceSource, ""
		case "enter":
			path := voicesample.CleanPath(m.path.Value())
			if path == "" {
				m.problem = "Type or drop the path of a recording."
				break
			}
			m.path.Blur()
			readFile := m.deps.readFile
			cmd = m.check(func(ctx context.Context) ([]float32, int, tts.Audio8VoiceProvenance, error) {
				samples, rate, err := readFile(ctx, path)
				if err != nil {
					return nil, 0, tts.Audio8VoiceProvenance{}, err
				}
				digest, err := tts.Audio8SourceDigest(path)
				return samples, rate, tts.Audio8VoiceProvenance{SourceFile: filepath.Base(path), SourceSHA256: digest}, err
			}, "")
		default:
			m.path, cmd = m.path.Update(msg)
		}
	case addVoiceChecking:
		if key == "esc" {
			m.stop()
			m.step = addVoiceSource
		}
	case addVoiceNoise:
		return m.noiseKey(key)
	case addVoiceWords:
		switch key {
		case "esc":
			m.words.Blur()
			m.step, m.problem = addVoiceSource, ""
		case "enter":
			if strings.TrimSpace(m.words.Value()) == "" {
				m.problem = "Type exactly what is said in the recording."
				break
			}
			m.words.Blur()
			m.step, m.cursor, m.problem = addVoiceName, 0, ""
			cmd = m.name.Focus()
		default:
			m.words, cmd = m.words.Update(msg)
		}
	case addVoiceName:
		cmd = m.nameKey(msg)
	case addVoiceSaved:
		return m.savedKey(key)
	}
	return m, cmd, addVoiceResult{}
}

func (m *addVoiceModel) nameKey(msg tea.KeyMsg) tea.Cmd {
	switch key := msg.String(); {
	case key == "esc":
		m.name.Blur()
		m.step, m.problem = addVoiceWords, ""
		return m.words.Focus()
	case key == "up", key == "down", key == "tab", key == "shift+tab":
		m.cursor = 1 - m.cursor
		if m.cursor == 0 {
			return m.name.Focus()
		}
		m.name.Blur()
	case m.cursor == 1 && key == " ":
		m.consent = !m.consent
		m.problem = ""
	case key == "enter":
		m.save()
	case m.cursor == 0:
		var cmd tea.Cmd
		m.name, cmd = m.name.Update(msg)
		return cmd
	}
	return nil
}

// voiceNameFrom makes a stored voice name out of whatever was typed.
func voiceNameFrom(typed string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(typed), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '_'
	}), "-")
}

func (m *addVoiceModel) save() {
	name := voiceNameFrom(m.name.Value())
	switch {
	case name == "":
		m.problem = "Give the voice a name."
		m.cursor = 0
		m.name.Focus()
		return
	case !m.consent:
		m.problem = "Confirm that you may use this voice: space ticks the box."
		m.cursor = 1
		m.name.Blur()
		return
	}
	modelsDir := config.ModelsDirFrom(m.cfg)
	for _, existing := range config.Drama3RegisteredVoiceNames(modelsDir) {
		if existing == name {
			m.problem = fmt.Sprintf("There is already a voice called %s. Choose another name.", name)
			m.cursor = 0
			m.name.Focus()
			return
		}
	}
	m.provenance.Consent = true
	voice, err := drama3.SaveVoice(modelsDir, drama3.Voice{
		Name: name, Transcript: m.words.Value(), Provenance: m.provenance,
	}, m.sample.Samples, m.sample.Rate, false)
	if err != nil {
		m.problem = sentence(err.Error())
		return
	}
	m.name.Blur()
	m.saved, m.step, m.problem = voice.Name, addVoiceSaved, ""
}

func (m addVoiceModel) savedKey(key string) (addVoiceModel, tea.Cmd, addVoiceResult) {
	name := m.saved
	switch key {
	case "enter":
		m.close()
		return m, nil, addVoiceResult{closed: true, use: name}
	case "esc":
		m.close()
		return m, nil, addVoiceResult{closed: true}
	case "p":
		return m, nil, addVoiceResult{preview: name}
	case "x":
		if err := drama3.RemoveVoice(config.ModelsDirFrom(m.cfg), name); err != nil {
			m.problem = sentence(err.Error())
			return m, nil, addVoiceResult{}
		}
		m.saved, m.step, m.cursor, m.consent = "", addVoiceSource, 0, false
		m.problem = "Deleted " + name + "."
		return m, nil, addVoiceResult{stopPreview: true}
	}
	return m, nil, addVoiceResult{}
}
