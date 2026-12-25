package voicesample

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
)

const testRate = 48000

// talk is a tone in 0.8 s phrases with 0.2 s pauses, over a faint hiss.
func talk(seconds, amplitude, hiss float64) []float32 {
	out := make([]float32, int(seconds*testRate))
	for i := range out {
		t := float64(i) / testRate
		v := hiss * math.Sin(float64(i)*float64(i%97))
		if math.Mod(t, 1) < 0.8 {
			v += amplitude * math.Sin(2*math.Pi*180*t)
		}
		out[i] = float32(v)
	}
	return out
}

func silence(seconds float64) []float32 { return make([]float32, int(seconds*testRate)) }

func TestPrepareTrimsAndLevels(t *testing.T) {
	in := append(append(silence(3), talk(12, 0.02, 0.0001)...), silence(4)...)
	got, err := Prepare(in, testRate)
	if err != nil {
		t.Fatal(err)
	}
	if s := got.Seconds(); s < 11.5 || s > 12.6 {
		t.Errorf("kept %.2fs of 12s of speech", s)
	}
	if len(got.Warnings) != 0 {
		t.Errorf("a clean recording warned: %v", got.Warnings)
	}
	var peak float64
	for _, v := range got.Samples {
		peak = max(peak, math.Abs(float64(v)))
	}
	if peak < 0.1 || peak > 0.9 {
		t.Errorf("a quiet recording was levelled to a peak of %.2f", peak)
	}
}

func TestPrepareCutsALongRecordingAtAPause(t *testing.T) {
	got, err := Prepare(talk(58, 0.3, 0.0001), testRate)
	if err != nil {
		t.Fatal(err)
	}
	s := got.Seconds()
	if s < 20 || s > MaxSeconds {
		t.Fatalf("kept %.1fs", s)
	}
	if phase := math.Mod(s, 1); phase < 0.78 {
		t.Errorf("cut at %.2fs, in the middle of a phrase", s)
	}
	if len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "Long recording") {
		t.Errorf("warnings = %v", got.Warnings)
	}
}

func TestPrepareRefusesWhatCannotBeCopied(t *testing.T) {
	if _, err := Prepare(silence(10), testRate); !errors.Is(err, ErrSilent) {
		t.Errorf("silence: %v", err)
	}
	if _, err := Prepare(nil, testRate); !errors.Is(err, ErrSilent) {
		t.Errorf("nothing: %v", err)
	}
	if _, err := Prepare(talk(10, 0.002, 0), testRate); !errors.Is(err, ErrTooQuiet) {
		t.Errorf("faint speech: %v", err)
	}
	if _, err := Prepare(talk(10, 0.1, 0.08), testRate); !errors.Is(err, ErrTooNoisy) {
		t.Errorf("speech lost in noise: %v", err)
	}
	if _, err := Prepare(talk(3, 0.3, 0.0001), testRate); err == nil || !strings.Contains(err.Error(), "seconds of speech") {
		t.Errorf("three seconds: %v", err)
	}
}

func TestPrepareWarnsAboutProblemsYouWouldHear(t *testing.T) {
	loud := talk(12, 2, 0.0001)
	for i, v := range loud {
		loud[i] = min(max(v, -1), 1)
	}
	for name, tt := range map[string]struct {
		in   []float32
		rate int
		want string
	}{
		"clipped": {loud, testRate, "Distorted"},
		"noisy":   {talk(12, 0.3, 0.05), testRate, "Loud background noise"},
		"short":   {talk(7, 0.3, 0.0001), testRate, "Short"},
		"muffled": {talk(12, 0.3, 0.0001), 16000, "low quality"},
	} {
		got, err := Prepare(tt.in, tt.rate)
		if err != nil || !strings.Contains(strings.Join(got.Warnings, " "), tt.want) {
			t.Errorf("%s: %v, %v", name, got.Warnings, err)
		}
	}
	// A 32-bit float recording can pass full scale without distorting.
	if got, err := Prepare(talk(12, 2, 0.0001), testRate); err != nil || len(got.Warnings) != 0 {
		t.Errorf("a hot float recording: %v, %v", got.Warnings, err)
	}
}

func TestMatchesAllowsOnlyRecogniserSlips(t *testing.T) {
	script := Scripts()[0].Text
	if !Matches(script, strings.ToLower(strings.ReplaceAll(script, "clicks", "click"))) {
		t.Error("one wrong word did not match")
	}
	if Matches(script, "What a lovely day it is outside today") || Matches(script, "") || Matches("", "") {
		t.Error("something else matched the script")
	}
}

func TestCleanPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	for in, want := range map[string]string{
		` '/a/My Voice.wav' `: "/a/My Voice.wav",
		`/a/My\ Voice.wav`:    "/a/My Voice.wav",
		`~/me.wav`:            filepath.Join(home, "me.wav"),
		`~ann/me.wav`:         "~ann/me.wav",
		"":                    "",
	} {
		if got := CleanPath(in); got != want {
			t.Errorf("CleanPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReadFileTakesRecorderAndPhoneFormats(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "me.wav")
	if err := audio.WriteWAVFloat32(path, testRate, talk(6, 0.3, 0)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadFile(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "folder") {
		t.Errorf("a folder: %v", err)
	}
	if _, _, err := ReadFile(t.Context(), filepath.Join(dir, "gone.wav")); err == nil || !strings.Contains(err.Error(), "no file") {
		t.Errorf("a missing file: %v", err)
	}

	float := filepath.Join(dir, "float.wav")
	raw := []byte("RIFF\x00\x00\x00\x00WAVEfmt \x10\x00\x00\x00")
	raw = binary.LittleEndian.AppendUint16(raw, 3)
	raw = binary.LittleEndian.AppendUint16(raw, 2)
	raw = binary.LittleEndian.AppendUint32(raw, testRate)
	raw = binary.LittleEndian.AppendUint32(raw, testRate*8)
	raw = binary.LittleEndian.AppendUint16(raw, 8)
	raw = binary.LittleEndian.AppendUint16(raw, 32)
	raw = append(raw, "data\x08\x00\x00\x00"...)
	raw = binary.LittleEndian.AppendUint32(raw, math.Float32bits(3))
	raw = binary.LittleEndian.AppendUint32(raw, math.Float32bits(1))
	if err := os.WriteFile(float, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, rate, err := ReadFile(t.Context(), float); err != nil || rate != testRate || len(got) != 1 || got[0] != 2 {
		t.Errorf("32-bit float stereo = %v at %d, %v", got, rate, err)
	}

	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	m4a := filepath.Join(dir, "- phone memo.m4a")
	if out, err := exec.Command(ffmpeg, "-v", "error", "-i", path, "file:"+m4a).CombinedOutput(); err != nil {
		t.Skipf("no m4a encoder: %s", out)
	}
	if got, _, err := ReadFile(t.Context(), m4a); err != nil || len(got) < 5*testRate {
		t.Errorf("m4a = %d samples, %v", len(got), err)
	}
	text := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(text, []byte("not audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadFile(t.Context(), text); err == nil {
		t.Error("a text file was read as a recording")
	}
}
