// Package audiocpp runs the native audio.cpp server Obey Voice uses for
// Drama 3 speech. The engine comes from the audio-cpp-native package.
package audiocpp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/qwen"
)

// Where the engine and the Drama 3 weights live under models_dir.
const (
	EngineSubdir = "audio-cpp"
	Drama3Subdir = "drama-3"
)

// The Drama 3 weights audio-cpp-native's models.json pins.
const (
	Drama3File     = "drama-3-backbone-8bit-experts-Q4_K_S.gguf"
	Drama3Bytes    = 24603394560
	drama3Repo     = "Jmica/Drama-3-GGUF"
	maxSocketBytes = 100
)

// supervise runs the server and kills it when stdin closes, which happens
// however Obey Voice ends: Ctrl-C, a crash or a force quit. Without it a dead
// render would leave the model's 25 GB in memory.
const supervise = `exec 3<&0
"$@" </dev/null 3<&- &
server=$!
(cat <&3 >/dev/null; kill -9 "$server" 2>/dev/null; rm -f s log; rmdir "$PWD" 2>/dev/null) &
exec 3<&-
wait "$server"`

// Options says which server binary to run and which model it loads.
type Options struct {
	Binary         string
	Device         Device
	Model          string
	ModelID        string
	Family         string
	SessionOptions []string
	// Streaming makes the server send audio while it generates.
	Streaming bool
	// Offloaded means part of the model runs on the CPU, which makes speech
	// slower than it plays.
	Offloaded bool
}

// Drama3Options resolves the installed engine and weights under modelsDir, or
// says exactly what is missing and where it goes.
func Drama3Options(ctx context.Context, modelsDir string) (Options, error) {
	if runtime.GOOS == "windows" {
		return Options{}, errors.New("drama-3 does not run on Windows yet")
	}
	o := Options{
		Binary:  filepath.Join(modelsDir, EngineSubdir, "bin", "audiocpp_server"),
		Model:   filepath.Join(modelsDir, Drama3Subdir, Drama3File),
		ModelID: "drama-3",
		Family:  "fish_drama3",
	}
	if info, err := os.Stat(o.Binary); err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		return Options{}, fmt.Errorf("the audio.cpp engine is not installed: unpack the audio-cpp-native package so that %s exists", o.Binary)
	}
	info, err := os.Stat(o.Model)
	if err != nil {
		return Options{}, fmt.Errorf("the Drama 3 model is not installed: download %s from huggingface.co/%s to %s", Drama3File, drama3Repo, o.Model)
	}
	if info.Size() != Drama3Bytes {
		return Options{}, fmt.Errorf("the Drama 3 model at %s is %d bytes, want %d: the download is incomplete or a different version", o.Model, info.Size(), int64(Drama3Bytes))
	}
	if o.Device, err = DetectDevice(ctx, o.Binary); err != nil {
		return Options{}, err
	}
	if o.SessionOptions, err = drama3Placement(o.Device); err != nil {
		return Options{}, err
	}
	o.Offloaded = !slices.Contains(o.SessionOptions, allOnGPU)
	return o, nil
}

// allOnGPU is the placement option when no expert layer runs on the CPU.
const allOnGPU = "moe_cpu_expert_layers=0"

// drama3Placement fits the model to the machine. The model's 40 expert layers
// can each run on the CPU instead, which is slower but frees GPU memory.
func drama3Placement(d Device) ([]string, error) {
	const (
		layers     = 40
		layerBytes = 551_000_000   // one layer's experts in the Q4_K_S file
		workspace  = 4_000_000_000 // 3 GB of caches and buffers measured, and 1 GB for other apps
		besideGPU  = 4_000_000_000 // system memory to have free when the GPU does the rest
		cpuOnly    = 9_000_000_000 // the same with no GPU: 7.1 GB measured
	)
	onCPU, hostNeeds := layers, int64(cpuOnly)
	if d.Backend != "cpu" {
		short := Drama3Bytes + workspace - d.FreeBytes
		onCPU, hostNeeds = int(max(0, (short+layerBytes-1)/layerBytes)), besideGPU
	}
	if onCPU > layers {
		return nil, fmt.Errorf("drama-3 needs at least %.1f GB of free GPU memory and %s has %.1f GB free: close whatever else is using it", float64(Drama3Bytes+workspace-layers*layerBytes)/1e9, d.Description, float64(d.FreeBytes)/1e9)
	}
	options := []string{
		fmt.Sprintf("moe_cpu_expert_layers=%d", onCPU),
		"fish_drama3.context_length=4096",
	}
	if onCPU == 0 {
		return options, nil
	}
	if d.HostFreeBytes < hostNeeds {
		return nil, fmt.Errorf("drama-3 needs %.0f GB of free system memory here and %.1f GB is free: close something large first", float64(hostNeeds)/1e9, float64(d.HostFreeBytes)/1e9)
	}
	return append(options,
		// Use the model file's own pages. The system can drop those when memory
		// runs short; a private copy of up to 22 GB can take the machine down.
		"moe_cpu_expert_mmap=true",
		// Decode audio in pieces, so a long take needs no more memory than a short one.
		"fish_drama3.codec_window_frames=32"), nil
}

// Server is one running audiocpp_server, reachable only through a socket in a
// directory private to this user.
type Server struct {
	Client  *http.Client
	dir     string
	cancel  context.CancelFunc
	done    chan struct{}
	err     error  // set before done closes
	lastLog string // set before done closes
}

// BaseURL is what requests made with Server.Client are addressed to.
const BaseURL = "http://audiocpp"

// Start launches the server and waits until the model is loaded. There is no
// time limit: loading 25 GB from a slow disk is slow, not stuck. ctx cancels
// the wait; Close ends the server.
func Start(ctx context.Context, o Options) (*Server, error) {
	dir, err := socketDir()
	if err != nil {
		return nil, err
	}
	socket := filepath.Join(dir, "s")
	logFile, err := os.Create(filepath.Join(dir, "log"))
	if err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("start audio.cpp: %w", err)
	}
	defer logFile.Close()

	mode := "offline"
	if o.Streaming {
		mode = "streaming"
	}
	args := []string{
		"--host", "unix:" + socket, "--backend", o.Device.Backend,
		"--device", strconv.Itoa(o.Device.Index), "--no-ui",
		// The engine's default is 4. Half leaves out hyperthreads and the desktop.
		"--threads", strconv.Itoa(max(4, runtime.NumCPU()/2)),
		"--model", o.Model, "--family", o.Family, "--model-id", o.ModelID,
		"--task", "tts", "--mode", mode,
	}
	for _, option := range o.SessionOptions {
		args = append(args, "--session-option", option)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(runCtx, "/bin/sh", append([]string{"-c", supervise, "sh", o.Binary}, args...)...)
	qwen.ConfigureWorkerCommand(cmd)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = logFile, logFile
	// The kernel closes lifeline if this process dies, and supervise is reading
	// the other end.
	stdin, lifeline, err := os.Pipe()
	if err != nil {
		cancel()
		os.RemoveAll(dir)
		return nil, fmt.Errorf("start audio.cpp: %w", err)
	}
	cmd.Stdin = stdin
	err = cmd.Start()
	stdin.Close()
	if err != nil {
		lifeline.Close()
		cancel()
		os.RemoveAll(dir)
		return nil, fmt.Errorf("start audio.cpp: %w", err)
	}

	s := &Server{dir: dir, cancel: cancel, done: make(chan struct{})}
	s.Client = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
	go func() {
		s.err = cmd.Wait()
		s.lastLog = s.logTail() // before lifeline closes: supervise then deletes it
		lifeline.Close()
		close(s.done)
	}()

	for !s.healthy(ctx) {
		select {
		case <-ctx.Done():
			s.Close()
			return nil, fmt.Errorf("start audio.cpp: %w", ctx.Err())
		case <-s.done:
			err := s.exitError()
			s.Close()
			return nil, err
		case <-time.After(100 * time.Millisecond):
		}
	}
	return s, nil
}

func (s *Server) healthy(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, BaseURL+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// Running reports whether the server process is still alive.
func (s *Server) Running() bool {
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

// Explain adds the server's own last words to a request error when the server
// has died, because the transport only knows that the socket closed.
func (s *Server) Explain(err error) error {
	select {
	case <-s.done:
		return errors.Join(err, s.exitError())
	case <-time.After(200 * time.Millisecond):
		return err
	}
}

func (s *Server) exitError() error {
	return fmt.Errorf("audio.cpp exited (%w): %s", cmp.Or(s.err, errors.New("exit status 0")), s.lastLog)
}

func (s *Server) logTail() string {
	raw, _ := os.ReadFile(filepath.Join(s.dir, "log"))
	raw = raw[max(0, len(raw)-2000):]
	return strings.TrimSpace(string(raw))
}

// Close stops the server, frees its memory and removes its socket.
func (s *Server) Close() {
	s.cancel()
	<-s.done
	s.Client.CloseIdleConnections()
	os.RemoveAll(s.dir)
}

// socketDir makes a directory only this user can enter. A Unix socket path is
// limited to about 104 bytes, so a long TMPDIR falls back to /tmp.
func socketDir() (string, error) {
	base := os.TempDir()
	if len(base) > maxSocketBytes-len("/obey-audiocpp-0123456789/s") {
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, "obey-audiocpp-")
	if err != nil {
		return "", fmt.Errorf("start audio.cpp: %w", err)
	}
	return dir, nil
}
