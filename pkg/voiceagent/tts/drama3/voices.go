package drama3

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/tts"
)

// Files of one registered voice.
const (
	voiceWAVFile  = "reference.wav"
	voiceMetaFile = "voice.json"
)

// Reference length limits. The recording shares the model's context with the
// speech it generates.
const (
	minReferenceSeconds = 1
	maxReferenceSeconds = 60
)

// ErrVoiceNotFound is returned when a name has no registered voice.
var ErrVoiceNotFound = errors.New("drama-3: no such registered voice")

// Voice is one registered voice: a recording and exactly what is said in it.
type Voice struct {
	Name       string                    `json:"name"`
	Transcript string                    `json:"transcript"`
	Locale     string                    `json:"locale,omitempty"`
	Seconds    float64                   `json:"seconds"`
	CreatedAt  time.Time                 `json:"created_at"`
	Provenance tts.Audio8VoiceProvenance `json:"provenance"`
	// Dir is where the voice is stored; it is not part of the saved record.
	Dir string `json:"-"`
}

// WAV is the voice's reference recording.
func (v Voice) WAV() string { return filepath.Join(v.Dir, voiceWAVFile) }

func voiceDir(modelsDir, name string) string {
	return filepath.Join(config.Drama3VoicesDir(modelsDir), name)
}

// SaveVoice stores a voice. An existing one is replaced only with overwrite,
// and stays in place if the replacement cannot be written.
func SaveVoice(modelsDir string, v Voice, samples []float32, sampleRate int, overwrite bool) (Voice, error) {
	name, err := config.CanonicalAudio8VoiceName(v.Name)
	if err != nil {
		return Voice{}, err
	}
	v.Name = name
	v.Transcript = strings.Join(strings.Fields(v.Transcript), " ")
	if v.Transcript == "" {
		return Voice{}, fmt.Errorf("drama-3: voice %q needs the exact transcript of its recording", name)
	}
	if sampleRate <= 0 {
		return Voice{}, fmt.Errorf("drama-3: the recording has no sample rate")
	}
	v.Seconds = float64(len(samples)) / float64(sampleRate)
	if v.Seconds < minReferenceSeconds || v.Seconds > maxReferenceSeconds {
		return Voice{}, fmt.Errorf("drama-3: the recording is %.1fs; use %d to %d seconds (10 to 30 works best)", v.Seconds, minReferenceSeconds, maxReferenceSeconds)
	}
	v.Dir = voiceDir(modelsDir, name)
	replacing := false
	if _, err := os.Stat(v.Dir); err == nil {
		if !overwrite {
			return Voice{}, fmt.Errorf("drama-3: voice %q already exists; pass --overwrite to replace it", name)
		}
		replacing = true
	}
	if v.CreatedAt.IsZero() {
		v.CreatedAt = time.Now().UTC()
	}

	root := config.Drama3VoicesDir(modelsDir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return Voice{}, fmt.Errorf("drama-3: create voice store: %w", err)
	}
	staging, err := os.MkdirTemp(root, "."+name+".")
	if err != nil {
		return Voice{}, fmt.Errorf("drama-3: stage voice %q: %w", name, err)
	}
	if err := writeVoice(staging, v, samples, sampleRate); err != nil {
		os.RemoveAll(staging)
		return Voice{}, fmt.Errorf("drama-3: save voice %q: %w", name, err)
	}
	if !replacing {
		if err := os.Rename(staging, v.Dir); err != nil {
			os.RemoveAll(staging)
			return Voice{}, fmt.Errorf("drama-3: save voice %q: %w", name, err)
		}
		return v, nil
	}
	previous := staging + ".old"
	if err := os.Rename(v.Dir, previous); err != nil {
		os.RemoveAll(staging)
		return Voice{}, fmt.Errorf("drama-3: replace voice %q: %w", name, err)
	}
	if err := os.Rename(staging, v.Dir); err != nil {
		if restore := os.Rename(previous, v.Dir); restore != nil {
			return Voice{}, fmt.Errorf("drama-3: replace voice %q: %w (the previous voice is at %s)", name, err, previous)
		}
		os.RemoveAll(staging)
		return Voice{}, fmt.Errorf("drama-3: replace voice %q: %w", name, err)
	}
	os.RemoveAll(previous)
	return v, nil
}

func writeVoice(dir string, v Voice, samples []float32, sampleRate int) error {
	if err := audio.WriteWAVFloat32(filepath.Join(dir, voiceWAVFile), sampleRate, samples); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, voiceMetaFile), append(raw, '\n'), 0o600)
}

// LoadVoice reads one registered voice.
func LoadVoice(modelsDir, name string) (Voice, error) {
	name, err := config.CanonicalAudio8VoiceName(name)
	if err != nil {
		return Voice{}, err
	}
	dir := voiceDir(modelsDir, name)
	raw, err := os.ReadFile(filepath.Join(dir, voiceMetaFile))
	if errors.Is(err, os.ErrNotExist) {
		return Voice{}, fmt.Errorf("%w: %s", ErrVoiceNotFound, name)
	}
	if err != nil {
		return Voice{}, fmt.Errorf("drama-3: read voice %q: %w", name, err)
	}
	var v Voice
	if err := json.Unmarshal(raw, &v); err != nil {
		return Voice{}, fmt.Errorf("drama-3: read voice %q: %w", name, err)
	}
	if v.Name != name || v.Transcript == "" {
		return Voice{}, fmt.Errorf("drama-3: voice %q has a damaged %s; register it again with --overwrite", name, voiceMetaFile)
	}
	v.Dir = dir
	if _, err := os.Stat(v.WAV()); err != nil {
		return Voice{}, fmt.Errorf("drama-3: voice %q has lost its recording: %w", name, err)
	}
	return v, nil
}

// ListVoices returns the registered voices in name order, skipping damaged ones.
func ListVoices(modelsDir string) ([]Voice, error) {
	entries, err := os.ReadDir(config.Drama3VoicesDir(modelsDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("drama-3: list voices: %w", err)
	}
	var out []Voice
	for _, entry := range entries {
		if v, err := LoadVoice(modelsDir, entry.Name()); err == nil {
			out = append(out, v)
		}
	}
	return out, nil
}

// RemoveVoice deletes a registered voice, damaged or not.
func RemoveVoice(modelsDir, name string) error {
	name, err := config.CanonicalAudio8VoiceName(name)
	if err != nil {
		return err
	}
	dir := voiceDir(modelsDir, name)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrVoiceNotFound, name)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("drama-3: remove voice %q: %w", name, err)
	}
	return nil
}
