//go:build unix

package audiocpp

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestMain lets this test binary stand in for audiocpp_server.
func TestMain(m *testing.M) {
	switch os.Getenv("FAKE_AUDIOCPP") {
	case "":
		os.Exit(m.Run())
	case "parent":
		// A render that starts the engine and is then killed outright.
		_ = os.Setenv("FAKE_AUDIOCPP", "serve")
		self, _ := os.Executable()
		s, err := join(context.Background(), Options{Binary: self})
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println(s.dir)
		time.Sleep(time.Hour)
	case "crash":
		fmt.Fprintln(os.Stderr, "error: bad GGUF magic")
		os.Exit(1)
	case "hang":
		time.Sleep(time.Hour)
	}
	fs := flag.NewFlagSet("server", flag.ContinueOnError)
	host := fs.String("host", "", "")
	for _, name := range []string{"backend", "device", "threads", "model", "family", "model-id", "task", "mode"} {
		fs.String(name, "", "")
	}
	fs.Bool("no-ui", false, "")
	fs.Func("session-option", "", func(string) error { return nil })
	if err := fs.Parse(os.Args[1:]); err != nil {
		os.Exit(2)
	}
	l, err := net.Listen("unix", strings.TrimPrefix(*host, "unix:"))
	if err != nil {
		os.Exit(3)
	}
	loaded := time.Now()
	if os.Getenv("FAKE_AUDIOCPP") == "slow" {
		loaded = loaded.Add(time.Second)
	}
	http.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		if time.Now().Before(loaded) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		fmt.Fprint(w, "{}")
	})
	http.HandleFunc("/die", func(http.ResponseWriter, *http.Request) {
		fmt.Fprintln(os.Stderr, "ggml_metal: out of memory")
		os.Exit(1)
	})
	_ = http.Serve(l, nil)
}

func join(ctx context.Context, o Options) (*Server, error) {
	return Join(ctx, o.Binary, o.Model, 0, func(context.Context) (Options, error) { return o, nil })
}

func gone(t *testing.T, dir string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was left behind", dir)
		}
	}
}

func fake(t *testing.T, mode string) Options {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	t.Setenv("FAKE_AUDIOCPP", mode)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Options{Binary: self, SessionOptions: []string{"a=1"}}
}

func TestStartServesThenCloseCleansUp(t *testing.T) {
	s, err := join(t.Context(), fake(t, "serve"))
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(s.dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("socket directory: %v, %v; want private", info, err)
	}
	if !s.Running() {
		t.Fatal("server is not running after Start")
	}
	s.Close()
	if s.Running() {
		t.Error("server still running after Close")
	}
	gone(t, s.dir)
}

func TestStartReportsWhyTheServerExited(t *testing.T) {
	_, err := join(t.Context(), fake(t, "crash"))
	if err == nil || !strings.Contains(err.Error(), "bad GGUF magic") {
		t.Fatalf("error = %v, want the server's own message", err)
	}
}

func TestStartStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := join(ctx, fake(t, "hang")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the context's", err)
	}
}

func TestExplainNamesACrashDuringARequest(t *testing.T) {
	s, err := join(t.Context(), fake(t, "serve"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.Client.Get(BaseURL + "/die")
	if err == nil {
		t.Fatal("request to a dying server succeeded")
	}
	if got := s.Explain(err).Error(); !strings.Contains(got, "out of memory") {
		t.Errorf("Explain() = %q, want the server's last words", got)
	}
}

const oneGPU = `{"devices":[{"backend":"cuda","index":1,"description":"Test GPU","type":"gpu","memory":{"free_bytes":32000000000}}]}`

func TestDrama3OptionsNamesWhatIsMissing(t *testing.T) {
	dir := t.TempDir()
	want := func(text string) {
		t.Helper()
		if _, err := Drama3Options(t.Context(), dir); err == nil || !strings.Contains(err.Error(), text) {
			t.Fatalf("error = %v, want %q", err, text)
		}
	}
	want("engine is not installed")
	bin := filepath.Join(dir, EngineSubdir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "audiocpp_server"), []byte("#!/bin/sh\necho '"+oneGPU+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	want("model is not installed")
	model := filepath.Join(dir, Drama3Subdir, Drama3File)
	if err := os.MkdirAll(filepath.Dir(model), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model, []byte("GGUF"), 0o600); err != nil {
		t.Fatal(err)
	}
	want("to replace it")
	if err := os.Truncate(model, Drama3Bytes); err != nil { // sparse: takes no disk space
		t.Skipf("no sparse files here: %v", err)
	}
	o, err := Drama3Options(t.Context(), dir)
	if err != nil {
		t.Fatalf("complete install refused: %v", err)
	}
	if o.Device.Backend != "cuda" || o.Device.Index != 1 || !slices.Contains(o.SessionOptions, "moe_cpu_expert_layers=0") {
		t.Errorf("options = %+v, want the GPU the engine listed with every layer on it", o)
	}
}

func TestServerDiesWithItsParent(t *testing.T) {
	cmd := exec.Command(fake(t, "parent").Binary)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	dir := strings.TrimSpace(line)
	if conn, err := net.Dial("unix", filepath.Join(dir, "s")); err != nil {
		t.Fatalf("engine is not up: %v", err)
	} else {
		defer conn.Close()
		if err := cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
		// The kernel closes this connection when the engine process is gone.
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		if _, err := conn.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("engine outlived its parent: read = %v", err)
		}
	}
	gone(t, dir)
}

// another starts a second process that uses the engine, as a render does.
func another(t *testing.T, o Options) (dir string, kill func()) {
	t.Helper()
	cmd := exec.Command(o.Binary)
	cmd.Env = append(os.Environ(), "FAKE_AUDIOCPP=parent")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	kill = sync.OnceFunc(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	t.Cleanup(kill)
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(line), kill
}

func TestProcessesShareOneEngineUntilTheLastLeaves(t *testing.T) {
	o := fake(t, "serve")
	dir, kill := another(t, o)
	s, err := Join(t.Context(), o.Binary, o.Model, 0, func(context.Context) (Options, error) {
		return Options{}, errors.New("a second engine was started")
	})
	if err != nil {
		t.Fatal(err)
	}
	if s.dir != dir {
		t.Fatalf("joined %s, want %s", s.dir, dir)
	}
	kill() // the process that started it
	time.Sleep(300 * time.Millisecond)
	if !s.Running() || !s.healthy(t.Context()) {
		t.Fatal("the engine died with the process that started it")
	}
	s.Close()
	gone(t, dir)
	next, err := join(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if next.dir == dir {
		t.Error("joined an engine that had stopped")
	}
}

func TestAKeptEngineWaitsForTheNextUser(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		leave      time.Duration // how long the first user stays
	}{{"after a conversation", "serve", time.Minute}, {"while it loads", "slow", 300 * time.Millisecond}} {
		t.Run(tc.name, func(t *testing.T) {
			o := fake(t, tc.mode)
			start := func(ctx context.Context, keep time.Duration) (*Server, bool, error) {
				started := false
				s, err := Join(ctx, o.Binary, o.Model, keep, func(context.Context) (Options, error) {
					started = true
					return o, nil
				})
				return s, started, err
			}
			ctx, cancel := context.WithTimeout(t.Context(), tc.leave)
			defer cancel()
			first, _, err := start(ctx, 3*time.Second)
			if err == nil {
				first.Close()
			} else if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
			time.Sleep(200 * time.Millisecond)
			next, started, err := start(t.Context(), 0)
			if err != nil {
				t.Fatal(err)
			}
			if started || !next.healthy(t.Context()) {
				t.Errorf("started another engine: %v", started)
			}
			next.Close()
			if time.Sleep(200 * time.Millisecond); ended(filepath.Join(next.dir, usersFile)) {
				t.Error("the engine left before its time")
			}
			gone(t, next.dir)
		})
	}
}

func TestStartingTogetherLoadsOneEngine(t *testing.T) {
	o := fake(t, "serve")
	var started atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			s, err := Join(t.Context(), o.Binary, o.Model, 0, func(context.Context) (Options, error) {
				started.Add(1)
				return o, nil
			})
			if err != nil {
				t.Error(err)
				return
			}
			t.Cleanup(s.Close)
		})
	}
	wg.Wait()
	if n := started.Load(); n != 1 {
		t.Errorf("%d engines were started", n)
	}
}

func TestLeavingAndJoiningAtOnceAlwaysGivesAWorkingEngine(t *testing.T) {
	o := fake(t, "serve")
	s, err := join(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		s.Close()
		if s, err = join(t.Context(), o); err != nil {
			t.Fatal(err)
		}
		if time.Sleep(100 * time.Millisecond); !s.healthy(t.Context()) {
			t.Fatal("joined an engine that was stopping")
		}
	}
	s.Close()
}

func TestAConversationInterruptsNarration(t *testing.T) {
	o := fake(t, "serve")
	narrator, err := join(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer narrator.Close()
	chat, err := join(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close()

	turn, done, err := narrator.Turn(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	stop := context.AfterFunc(turn, done)
	defer stop()
	began := time.Now()
	_, spoke, err := chat.Turn(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(began); waited > time.Second || !Yielded(turn) {
		t.Errorf("the conversation waited %v, yielded %v", waited, Yielded(turn))
	}
	short, cancel := context.WithTimeout(t.Context(), quiet+500*time.Millisecond)
	defer cancel()
	if _, _, err := narrator.Turn(short, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("narration started during a conversation: %v", err)
	}
	spoke()
	again, done, err := narrator.Turn(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	done()
	if Yielded(again) {
		t.Error("an undisturbed turn says it yielded")
	}
}
