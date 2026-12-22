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
		s, err := Start(context.Background(), Options{Binary: self})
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
	http.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "{}") })
	http.HandleFunc("/die", func(http.ResponseWriter, *http.Request) {
		fmt.Fprintln(os.Stderr, "ggml_metal: out of memory")
		os.Exit(1)
	})
	_ = http.Serve(l, nil)
}

func fake(t *testing.T, mode string) Options {
	t.Helper()
	t.Setenv("FAKE_AUDIOCPP", mode)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Options{Binary: self, SessionOptions: []string{"a=1"}}
}

func TestStartServesThenCloseCleansUp(t *testing.T) {
	s, err := Start(t.Context(), fake(t, "serve"))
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
	if _, err := os.Stat(s.dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("socket directory left behind: %v", err)
	}
}

func TestStartReportsWhyTheServerExited(t *testing.T) {
	_, err := Start(t.Context(), fake(t, "crash"))
	if err == nil || !strings.Contains(err.Error(), "bad GGUF magic") {
		t.Fatalf("error = %v, want the server's own message", err)
	}
}

func TestStartStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := Start(ctx, fake(t, "hang")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the context's", err)
	}
}

func TestExplainNamesACrashDuringARequest(t *testing.T) {
	s, err := Start(t.Context(), fake(t, "serve"))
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
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was left behind", dir)
		}
	}
}
