package voicesample

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
)

const maxFileBytes = 1 << 30

// CleanPath reads a path as it was typed, pasted or dropped on the terminal:
// quoted, with escaped spaces, or starting at the home folder.
func CleanPath(path string) string {
	path = strings.TrimSpace(path)
	if len(path) >= 2 && (path[0] == '\'' || path[0] == '"') && path[len(path)-1] == path[0] {
		path = path[1 : len(path)-1]
	} else if filepath.Separator == '/' {
		var b strings.Builder
		escaped := false
		for _, r := range path {
			if r == '\\' && !escaped {
				escaped = true
				continue
			}
			escaped = false
			b.WriteRune(r)
		}
		path = b.String()
	}
	if rest, ok := strings.CutPrefix(path, "~"); ok && (rest == "" || rest[0] == '/' || rest[0] == filepath.Separator) {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, rest)
		}
	}
	return path
}

// ReadFile reads a recording as mono samples. WAV is read directly; anything
// else, such as a phone's m4a, needs ffmpeg.
func ReadFile(ctx context.Context, path string) ([]float32, int, error) {
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, 0, fmt.Errorf("no file at %s", path)
	case err != nil:
		return nil, 0, err
	case info.IsDir():
		return nil, 0, fmt.Errorf("%s is a folder: choose one recording in it", path)
	case info.Size() > maxFileBytes:
		return nil, 0, fmt.Errorf("%s is too large: trim it to the part you want", filepath.Base(path))
	}
	samples, rate, wavErr := audio.ReadWAVFloat32(path)
	if wavErr == nil {
		return samples, rate, nil
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, 0, fmt.Errorf("%s is not a WAV this app can read: save it as WAV, or install ffmpeg to use other formats", filepath.Base(path))
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, 0, err
	}
	dir, err := os.MkdirTemp("", "obey-voice-sample-")
	if err != nil {
		return nil, 0, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "sample.wav")
	cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-v", "error", "-i", "file:"+abs, "-t", "300", "-vn", "-ac", "1", "-c:a", "pcm_s16le", out)
	if _, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, fmt.Errorf("%s has no sound this app can read", filepath.Base(path))
	}
	return audio.ReadWAVFloat32(out)
}
