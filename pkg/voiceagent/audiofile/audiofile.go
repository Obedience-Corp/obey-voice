// Package audiofile reads a finished audio file as mono samples, a piece at a
// time, so a long one is never held in memory whole.
package audiofile

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/wav"
)

// decodedRate is the rate other formats are decoded to.
const decodedRate = 48000

// File is an audio file that has been checked and can be read once or more.
type File struct {
	Path string
	Name string
	Rate int
	// Length is zero when the file does not say.
	Length time.Duration

	format *wav.WAVFormat // nil for a file ffmpeg reads
	ffmpeg string
}

// Open checks that path is a file with sound in it. A 16-bit WAV is read
// directly; every other format needs ffmpeg.
func Open(ctx context.Context, path string) (*File, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	f := &File{Path: path, Name: filepath.Base(path)}
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("no file at %s", path)
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("%s is not a file", path)
	}
	if format, err := readFormat(path, info.Size()); err == nil {
		if format.Frames() == 0 {
			return nil, fmt.Errorf("%s has no sound in it", f.Name)
		}
		f.format, f.Rate = &format, format.SampleRate
		f.Length = time.Duration(float64(format.Frames()) / float64(format.SampleRate) * float64(time.Second))
		return f, nil
	}
	if f.ffmpeg, err = exec.LookPath("ffmpeg"); err != nil {
		return nil, fmt.Errorf("%s is not a 16-bit WAV: save it as one, or install ffmpeg to play other formats", f.Name)
	}
	f.Rate = decodedRate
	probe, err := f.decoder(ctx, "-t", "1").Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(probe) < 2 {
		return nil, fmt.Errorf("%s has no sound that can be played", f.Name)
	}
	f.Length = probeLength(ctx, path)
	return f, nil
}

func readFormat(path string, size int64) (wav.WAVFormat, error) {
	in, err := os.Open(path)
	if err != nil {
		return wav.WAVFormat{}, err
	}
	defer in.Close()
	return wav.ReadWAVFormat(in, size)
}

func (f *File) decoder(ctx context.Context, limit ...string) *exec.Cmd {
	args := []string{"-nostdin", "-v", "error", "-protocol_whitelist", "file,pipe", "-i", "file:" + f.Path}
	args = append(args, limit...)
	args = append(args, "-vn", "-ac", "1", "-ar", strconv.Itoa(decodedRate), "-f", "s16le", "pipe:1")
	return exec.CommandContext(ctx, f.ffmpeg, args...)
}

func probeLength(ctx context.Context, path string) time.Duration {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		return 0
	}
	out, err := exec.CommandContext(ctx, ffprobe, "-v", "error", "-protocol_whitelist", "file,pipe",
		"-show_entries", "format=duration", "-of", "csv=p=0", "file:"+path).Output()
	if err != nil {
		return 0
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || seconds <= 0 {
		return 0
	}
	return time.Duration(seconds * float64(time.Second))
}

// Read gives the file's sound to write in pieces of a tenth of a second, in
// order, until the end, an error, or ctx is done.
func (f *File) Read(ctx context.Context, write func([]float32) error) error {
	if f.format != nil {
		in, err := os.Open(f.Path)
		if err != nil {
			return err
		}
		defer in.Close()
		data := io.NewSectionReader(in, f.format.DataOffset, f.format.DataBytes)
		return pieces(ctx, data, f.format.Channels, f.Rate, write)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := f.decoder(ctx)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	err = pieces(ctx, out, 1, f.Rate, write)
	if err != nil {
		cancel()
	}
	if waitErr := cmd.Wait(); err == nil && waitErr != nil {
		err = fmt.Errorf("%s could not be read to the end: %w", f.Name, waitErr)
	}
	return err
}

func pieces(ctx context.Context, in io.Reader, channels, rate int, write func([]float32) error) error {
	reader := bufio.NewReaderSize(in, 1<<16)
	frame := 2 * channels
	buf := make([]byte, max(1, rate/10)*frame)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.ReadFull(reader, buf)
		if n >= frame {
			samples := make([]float32, n/frame)
			for i := range samples {
				sum := 0
				for c := range channels {
					sum += int(int16(binary.LittleEndian.Uint16(buf[i*frame+2*c:])))
				}
				samples[i] = float32(sum) / float32(channels) / 32768
			}
			if err := write(samples); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
