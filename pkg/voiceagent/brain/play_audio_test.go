package brain

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ollama/ollama/api"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
)

type fakeAudioPlayer struct {
	paths []string
	err   error
}

func (f *fakeAudioPlayer) Queue(_ context.Context, path string) (string, error) {
	f.paths = append(f.paths, path)
	return "Queued.", f.err
}

func TestPlayAudioIsOfferedOnlyWhereSomeoneCanHearIt(t *testing.T) {
	o, _ := controlModel(t)
	worker, _ := controlModel(t)
	worker.cfg.IsWorker = true
	live := StreamOptions{ToolsEnabled: true, RouterToolsPolicy: RouterToolsDirect, AudioPlayer: &fakeAudioPlayer{}}
	with := func(f func(*StreamOptions)) StreamOptions {
		opts := live
		f(&opts)
		return opts
	}
	for name, tc := range map[string]struct {
		brain *OllamaBrain
		opts  StreamOptions
		want  bool
	}{
		"live direct": {o, live, true},
		"no player":   {o, with(func(s *StreamOptions) { s.AudioPlayer = nil }), false},
		"worker":      {worker, live, false},
		"background":  {o, with(func(s *StreamOptions) { s.Background = true }), false},
		"discussion":  {o, with(func(s *StreamOptions) { s.Discussion = &discussion.Directive{} }), false},
		"tools off":   {o, with(func(s *StreamOptions) { s.ToolsEnabled = false }), false},
		"route only":  {o, with(func(s *StreamOptions) { s.RouterToolsPolicy = RouterToolsRouteOnly }), false},
	} {
		if got := hasTool(tc.brain.turnToolSession(t.Context(), tc.opts).tools(), playAudioToolName); got != tc.want {
			t.Errorf("%s: play_audio offered = %t", name, got)
		}
	}
}

func TestPlayAudioCall(t *testing.T) {
	dir := t.TempDir()
	call := func(path string) api.ToolCall {
		return api.ToolCall{Function: api.ToolCallFunction{Name: playAudioToolName, Arguments: mustArgs(map[string]any{"path": path})}}
	}
	player := &fakeAudioPlayer{}
	s := &toolSession{audio: player}
	if got := s.execute(t.Context(), dir, call("out/song.wav")); got != "Queued." {
		t.Fatalf("result = %q", got)
	}
	if want := filepath.Join(dir, "out", "song.wav"); len(player.paths) != 1 || player.paths[0] != want {
		t.Fatalf("queued %q, want %q", player.paths, want)
	}
	if got := s.execute(t.Context(), dir, call(" ")); !strings.HasPrefix(got, "error:") || len(player.paths) != 1 {
		t.Fatalf("no path: %q, queued %d", got, len(player.paths))
	}
	player.err = errors.New("no file there")
	if got := s.execute(t.Context(), dir, call("gone.wav")); got != "error: no file there" {
		t.Fatalf("missing file: %q", got)
	}
	if got := (&toolSession{}).execute(t.Context(), dir, call("a.wav")); !strings.HasPrefix(got, "error:") {
		t.Fatalf("not offered: %q", got)
	}
	fenced := &toolSession{audio: player, boundary: NewBoundary(dir)}
	if got := fenced.execute(t.Context(), dir, call("/elsewhere/a.wav")); !strings.HasPrefix(got, "error:") || len(player.paths) != 2 {
		t.Fatalf("outside the boundary: %q", got)
	}
}
