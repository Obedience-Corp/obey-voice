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
	"sync"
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

// supervise runs the server and kills it when nobody holds the write end of its
// stdin any more, which happens however Obey Voice ends: Ctrl-C, a crash or a
// force quit. Without it a dead render would leave the model's 25 GB in memory.
// Each line it reads is a new user, confirmed with a file: one that arrives as
// the last leaves gets no answer. The log stays after a crash for the users to read.
const supervise = `exec 3<&0
"$@" </dev/null 3<&- &
server=$!
(while read -r user <&3; do : >"in.$user"; done; rm -f log; kill -9 "$server") 2>/dev/null &
watcher=$!
exec 3<&-
wait "$server"
code=$?
kill "$watcher" 2>/dev/null
rm -f s users in.*
rmdir "$PWD" 2>/dev/null
exit "$code"`

// Options says which server binary to run and which model it loads.
type Options struct {
	Binary         string
	Device         Device
	Model          string
	ModelID        string
	Family         string
	SessionOptions []string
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
	binary, model := drama3Paths(modelsDir)
	o := Options{
		Binary:  binary,
		Model:   model,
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

// JoinDrama3 connects to the Drama 3 engine every Obey Voice process shares,
// starting it for the first one.
func JoinDrama3(ctx context.Context, modelsDir string) (*Server, error) {
	binary, model := drama3Paths(modelsDir)
	return Join(ctx, binary, model, func(ctx context.Context) (Options, error) {
		return Drama3Options(ctx, modelsDir)
	})
}

func drama3Paths(modelsDir string) (binary, model string) {
	return filepath.Join(modelsDir, EngineSubdir, "bin", "audiocpp_server"),
		filepath.Join(modelsDir, Drama3Subdir, Drama3File)
}

// Server is one user's hold on a running audiocpp_server, reachable only
// through a socket in a directory private to this account.
type Server struct {
	Client *http.Client
	// Offloaded is the option the engine was started with.
	Offloaded bool

	dir, state string
	users      *os.File // holding it keeps the engine alive
	left       chan struct{}
	leave      func()
	done       chan struct{}
	lastLog    string // set before done closes
}

// BaseURL is what requests made with Server.Client are addressed to.
const BaseURL = "http://audiocpp"

func newServer(dir string, users *os.File) *Server {
	s := &Server{dir: dir, users: users, left: make(chan struct{}), done: make(chan struct{})}
	s.leave = sync.OnceFunc(func() {
		close(s.left)
		s.Client.CloseIdleConnections()
		s.users.Close()
	})
	s.Client = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "s"))
		},
	}}
	go func() {
		for {
			select {
			case <-s.left:
				return
			case <-time.After(100 * time.Millisecond):
			}
			if ended(filepath.Join(dir, usersFile)) {
				s.lastLog = s.logTail()
				close(s.done)
				return
			}
		}
	}()
	return s
}

// launch starts the server and waits until the model is loaded. There is no
// time limit: loading 25 GB from a slow disk is slow, not stuck. ctx cancels
// the wait.
func launch(ctx context.Context, o Options) (*Server, error) {
	dir, err := socketDir()
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Server, error) {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("start audio.cpp: %w", err)
	}
	logFile, err := os.Create(filepath.Join(dir, "log"))
	if err != nil {
		return fail(err)
	}
	defer logFile.Close()

	args := []string{
		"--host", "unix:" + filepath.Join(dir, "s"), "--backend", o.Device.Backend,
		"--device", strconv.Itoa(o.Device.Index), "--no-ui",
		// The engine's default is 4. Half leaves out hyperthreads and the desktop.
		"--threads", strconv.Itoa(max(4, runtime.NumCPU()/2)),
		"--model", o.Model, "--family", o.Family, "--model-id", o.ModelID,
		"--task", "tts", "--mode", "streaming",
	}
	for _, option := range o.SessionOptions {
		args = append(args, "--session-option", option)
	}
	stdin, users, err := makeUsers(filepath.Join(dir, usersFile))
	if err != nil {
		return fail(err)
	}
	// The engine outlives this process when another one is using it.
	cmd := exec.CommandContext(context.Background(), "/bin/sh", append([]string{"-c", supervise, "sh", o.Binary}, args...)...)
	qwen.ConfigureWorkerCommand(cmd)
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, logFile, logFile
	err = cmd.Start()
	stdin.Close()
	if err != nil {
		users.Close()
		return fail(err)
	}
	go func() { _ = cmd.Wait() }()

	s := newServer(dir, users)
	s.Offloaded = o.Offloaded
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

// Running reports whether this user can still make requests.
func (s *Server) Running() bool {
	select {
	case <-s.done:
		return false
	case <-s.left:
		return false
	default:
		return true
	}
}

// Explain adds the server's own last words to a request error when the server
// has died, because the transport only knows that the socket closed.
func (s *Server) Explain(err error) error {
	wait := 500 * time.Millisecond
	if conn, dialErr := net.Dial("unix", filepath.Join(s.dir, "s")); dialErr == nil {
		conn.Close()
	} else {
		wait = 10 * time.Second // it is dead: only its last words are missing
	}
	select {
	case <-s.done:
		return errors.Join(err, s.exitError())
	case <-time.After(wait):
		return err
	}
}

func (s *Server) exitError() error {
	return fmt.Errorf("audio.cpp exited: %s", cmp.Or(s.lastLog, "it left no message"))
}

func (s *Server) logTail() string {
	raw, _ := os.ReadFile(filepath.Join(s.dir, "log"))
	raw = raw[max(0, len(raw)-2000):]
	return strings.TrimSpace(string(raw))
}

// Close leaves the engine. The last user out ends it and frees its memory.
func (s *Server) Close() {
	s.leave()
	select {
	case <-s.done:
		os.RemoveAll(s.dir) // a crashed engine's log
	default:
	}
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
