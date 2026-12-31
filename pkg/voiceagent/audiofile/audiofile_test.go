package audiofile

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeWAV(t *testing.T, name string, channels, rate int, samples []int16) string {
	t.Helper()
	data := make([]byte, 0, 44+2*len(samples))
	data = append(data, "RIFF"...)
	data = binary.LittleEndian.AppendUint32(data, uint32(36+2*len(samples)))
	data = append(data, "WAVEfmt "...)
	data = binary.LittleEndian.AppendUint32(data, 16)
	data = binary.LittleEndian.AppendUint16(data, 1)
	data = binary.LittleEndian.AppendUint16(data, uint16(channels))
	data = binary.LittleEndian.AppendUint32(data, uint32(rate))
	data = binary.LittleEndian.AppendUint32(data, uint32(rate*channels*2))
	data = binary.LittleEndian.AppendUint16(data, uint16(channels*2))
	data = binary.LittleEndian.AppendUint16(data, 16)
	data = append(data, "data"...)
	data = binary.LittleEndian.AppendUint32(data, uint32(2*len(samples)))
	for _, s := range samples {
		data = binary.LittleEndian.AppendUint16(data, uint16(s))
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readAll(t *testing.T, f *File) (out []float32, largest int) {
	t.Helper()
	if err := f.Read(t.Context(), func(s []float32) error {
		out = append(out, s...)
		largest = max(largest, len(s))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out, largest
}

func TestReadsAStereoWAVAsMonoInPieces(t *testing.T) {
	const rate, frames = 8000, 8000 + 123
	samples := make([]int16, 0, 2*frames)
	for range frames {
		samples = append(samples, 16384, 0)
	}
	f, err := Open(t.Context(), writeWAV(t, "two.wav", 2, rate, samples))
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "two.wav" || f.Rate != rate || f.Length.Round(time.Millisecond) != 1015*time.Millisecond {
		t.Fatalf("file = %+v", f)
	}
	got, largest := readAll(t, f)
	if len(got) != frames || largest > rate/10 {
		t.Fatalf("read %d samples in pieces of up to %d, want %d and %d", len(got), largest, frames, rate/10)
	}
	if got[0] != 0.25 || got[frames-1] != 0.25 {
		t.Fatalf("mixed to %v and %v, want 0.25", got[0], got[frames-1])
	}
}

func TestReadStops(t *testing.T) {
	f, err := Open(t.Context(), writeWAV(t, "long.wav", 1, 8000, make([]int16, 80000)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	pieces := 0
	err = f.Read(ctx, func([]float32) error { pieces++; cancel(); return nil })
	if !errors.Is(err, context.Canceled) || pieces != 1 {
		t.Fatalf("read %d pieces, err %v", pieces, err)
	}
	stop := errors.New("stop")
	if err := f.Read(t.Context(), func([]float32) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("err = %v, want the writer's", err)
	}
}

func TestOpenRefuses(t *testing.T) {
	text := filepath.Join(t.TempDir(), "notes.mp3")
	if err := os.WriteFile(text, []byte("not sound"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ path, want string }{
		"missing": {filepath.Join(t.TempDir(), "gone.wav"), "no file at"},
		"folder":  {t.TempDir(), "is not a file"},
		"empty":   {writeWAV(t, "empty.wav", 1, 8000, nil), "no sound in it"},
		"text":    {text, "notes.mp3"},
	} {
		if _, err := Open(t.Context(), tc.path); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	t.Setenv("PATH", "")
	if _, err := Open(t.Context(), text); err == nil || !strings.Contains(err.Error(), "install ffmpeg") {
		t.Errorf("without ffmpeg: err = %v", err)
	}
}

func TestReadsOtherFormatsWithFFmpeg(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	const rate = 16000
	tone := make([]int16, 2*rate)
	for i := range tone {
		tone[i] = int16(8000 * math.Sin(2*math.Pi*440*float64(i)/rate))
	}
	out := filepath.Join(t.TempDir(), "tone.flac")
	if msg, err := exec.Command(ffmpeg, "-v", "error", "-i", writeWAV(t, "tone.wav", 1, rate, tone), out).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot write flac: %s", msg)
	}
	f, err := Open(t.Context(), out)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := readAll(t, f)
	if seconds := float64(len(got)) / float64(f.Rate); math.Abs(seconds-2) > 0.05 {
		t.Fatalf("read %.2f s, want 2", seconds)
	}
}
