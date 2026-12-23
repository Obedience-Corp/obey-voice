//go:build !windows

package hostctl

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
)

// background stands in for the system's services: the host it starts is in
// this process.
type background struct {
	t       *testing.T
	dir     string
	fail    error // why the host does not start
	open    []host.Conversation
	process *Process
	starts  int
	stops   int
	login   atomic.Bool
}

func (b *background) Supported() bool        { return true }
func (b *background) AtLogin() (bool, error) { return b.login.Load(), nil }
func (b *background) SetAtLogin(_ context.Context, on bool) error {
	b.login.Store(on)
	return nil
}

func (b *background) Start(context.Context) error {
	b.starts++
	if b.fail != nil {
		return Failed(b.dir, b.fail)
	}
	creds, err := netapi.LoadOrCreateCredentials(b.dir)
	if err != nil {
		return err
	}
	b.process = &Process{
		Credentials: creds, Name: "desk", Command: "obey-voice", Program: filepath.Join(b.dir, "program"), Version: "v1", Background: true,
		Conversations: func() []host.Conversation { return b.open },
	}
	b.process.Stop = func() {
		go b.process.Close()
	}
	if err := b.process.Claim(); err != nil {
		return err
	}
	b.process.SetAddress("192.0.2.7", false)
	b.t.Cleanup(b.process.Close)
	return b.process.Serve(context.Background())
}

func (b *background) Stop(context.Context) error { b.stops++; return nil }

func newHost(t *testing.T) (*Host, *background) {
	t.Helper()
	config := t.TempDir()
	h := New(config, "obey-voice", "/opt/obey-voice")
	b := &background{t: t, dir: h.dir}
	h.runner = b
	return h, b
}

func status(t *testing.T, h *Host) Status {
	t.Helper()
	s, err := h.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOnCodeAndOff(t *testing.T) {
	h, b := newHost(t)
	if s := status(t, h); s.On || !s.Supported || s.Name == "" || s.Devices == nil {
		t.Fatalf("before: %+v", s)
	}
	if _, err := h.Code(t.Context(), false); !errors.Is(err, ErrOff) {
		t.Fatalf("a code while it is off: %v", err)
	}
	if err := h.TurnOn(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := h.TurnOn(t.Context()); err != nil || b.starts != 1 {
		t.Fatalf("on twice: %v, started %d times", err, b.starts)
	}
	if s := status(t, h); !s.On || s.AtLogin || s.Address != "192.0.2.7" || s.Name != "desk" || s.Code != nil {
		t.Fatalf("on: %+v", s)
	}
	first, err := h.Code(t.Context(), false)
	if err != nil || first.Command != "obey-voice connect 192.0.2.7 --code "+first.Code || !host.IsCode(first.Code) || first.Expired() {
		t.Fatalf("%+v, %v", first, err)
	}
	if again, err := h.Code(t.Context(), false); err != nil || again.Code != first.Code {
		t.Fatalf("asked again: %+v, %v", again, err)
	}
	fresh, err := h.Code(t.Context(), true)
	if err != nil || fresh.Code == first.Code {
		t.Fatalf("a new one: %+v, %v", fresh, err)
	}
	if s := status(t, h); s.Code == nil || s.Code.Code != fresh.Code {
		t.Fatalf("the status has %+v", s.Code)
	}
	b.process.Used()
	if s := status(t, h); s.Code != nil {
		t.Fatalf("a used code is still shown: %+v", s.Code)
	}
	b.open = make([]host.Conversation, 2)
	ended, err := h.TurnOff(t.Context())
	if err != nil || ended != 2 || b.stops != 1 {
		t.Fatalf("off: %d ended, %v, stopped %d times", ended, err, b.stops)
	}
	if s := status(t, h); s.On {
		t.Fatal("still on")
	}
}

func TestOnlyThisUserCanAsk(t *testing.T) {
	h, _ := newHost(t)
	if err := os.MkdirAll(h.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := h.TurnOn(t.Context()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Dir(socketPath(h.dir)))
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("the socket's directory is %v, %v", info.Mode(), err)
	}
	if long := socketPath("/" + strings.Repeat("long/", 40)); len(long) > 100 {
		t.Errorf("a path too long for a socket: %s", long)
	}
}

func TestKeysOnlyTheShellHasAreNamed(t *testing.T) {
	h, _ := newHost(t)
	if err := h.TurnOn(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXAMPLE_API_KEY", "secret")
	// This host is in the same process, so it has the key too.
	if s := status(t, h); len(s.ShellKeys) != 0 {
		t.Fatalf("a key the host has: %v", s.ShellKeys)
	}
	if keys := apiKeys(); !slices.Contains(keys, "EXAMPLE_API_KEY") || slices.Contains(keys, "secret") {
		t.Fatalf("%v", keys)
	}
}

func TestDevices(t *testing.T) {
	h, b := newHost(t)
	if err := h.TurnOn(t.Context()); err != nil {
		t.Fatal(err)
	}
	made, err := b.process.Credentials.RefreshPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	_, id, err := b.process.Credentials.ExchangePairingCodeForDevice(made.Code, "tablet")
	if err != nil {
		t.Fatal(err)
	}
	if s := status(t, h); len(s.Devices) != 1 || s.Devices[0].Allowed || s.Devices[0].Connected || len(s.Waiting()) != 1 {
		t.Fatalf("paired: %+v", s.Devices)
	}
	if err := h.Allow(id); err != nil {
		t.Fatal(err)
	}
	b.open = []host.Conversation{{ID: "1", Device: host.Device{ID: id}}, {ID: "2", Device: host.Device{ID: id}, Links: 1}}
	s := status(t, h)
	if d := s.Devices[0]; !d.Allowed || !d.Connected || d.Conversations != 2 || s.Conversations != 2 {
		t.Fatalf("connected: %+v", s)
	}
	if err := h.Disallow(id); err != nil || status(t, h).Devices[0].Allowed {
		t.Fatalf("still allowed, %v", err)
	}
	if err := h.Remove(id); err != nil || len(status(t, h).Devices) != 0 {
		t.Fatalf("still there, %v", err)
	}
}

func TestAPortInUse(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	port := taken.Addr().(*net.TCPAddr).Port
	_, err = Listen([]string{net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}, false)
	busy, ok := errors.AsType[*PortError](err)
	if !ok || busy.Port != port || busy.Free <= port {
		t.Fatalf("%v (%+v)", err, busy)
	}

	h, b := newHost(t)
	b.fail = busy
	err = h.TurnOn(t.Context())
	if got, ok := errors.AsType[*PortError](err); !ok || *got != *busy {
		t.Fatalf("turning it on: %v", err)
	}
	if b.stops != 1 {
		t.Error("it is left failing over and over")
	}
	if err := h.OnPort(busy.Free); err != nil {
		t.Fatal(err)
	}
	b.fail = nil
	if err := h.TurnOn(t.Context()); err != nil {
		t.Fatal(err)
	}
	if kept, err := h.Settings(); err != nil || kept.Port != busy.Free || kept.Program != "/opt/obey-voice" {
		t.Fatalf("%+v, %v", kept, err)
	}
}

// One that fails at login has nobody waiting for it: the status says why.
func TestAFailureAtLoginIsShown(t *testing.T) {
	h, _ := newHost(t)
	if err := Failed(h.dir, &PortError{Port: 7263}); err != nil {
		t.Fatal(err)
	}
	if s := status(t, h); s.On || !strings.Contains(s.Problem, "7263") {
		t.Fatalf("%+v", s)
	}
	if err := h.TurnOn(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s := status(t, h); s.Problem != "" {
		t.Fatalf("on, with the problem %q", s.Problem)
	}
}

func TestOneHostForADirectory(t *testing.T) {
	h, b := newHost(t)
	if err := h.TurnOn(t.Context()); err != nil {
		t.Fatal(err)
	}
	second := &Process{Credentials: b.process.Credentials}
	if err := second.Claim(); !errors.Is(err, ErrRunning) {
		t.Fatalf("a second host: %v", err)
	}
	b.process.Close()
	if err := second.Claim(); err != nil {
		t.Fatalf("after the first: %v", err)
	}
	second.Close()
}

func TestWatchTellsOfChangesOnly(t *testing.T) {
	h, b := newHost(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	updates := h.Watch(ctx)
	if first := <-updates; first.Err != nil || first.Status.On {
		t.Fatalf("%+v", first)
	}
	if err := h.TurnOn(ctx); err != nil {
		t.Fatal(err)
	}
	if next := <-updates; !next.Status.On {
		t.Fatalf("%+v", next)
	}
	select {
	case again := <-updates:
		t.Fatalf("nothing changed: %+v", again)
	case <-time.After(3 * watchEvery):
	}
	b.login.Store(true)
	if next := <-updates; !next.Status.AtLogin {
		t.Fatalf("%+v", next)
	}
}

func TestAScreenHearsThatItsCodeExpired(t *testing.T) {
	sent := time.Now()
	s := Status{On: true, Code: &Code{Expires: sent.Add(10 * time.Second)}}
	for after, want := range map[time.Duration]bool{9 * time.Second: false, 10 * time.Second: true, time.Minute: true} {
		if got := outdated(s, sent, sent.Add(after)); got != want {
			t.Errorf("after %v: %v, want %v", after, got, want)
		}
	}
	if outdated(s, sent.Add(11*time.Second), sent.Add(12*time.Second)) {
		t.Error("told of it twice")
	}
}

func TestAnUpdateRestartsItOnceNoCodeWaits(t *testing.T) {
	dir := t.TempDir()
	creds, err := netapi.LoadOrCreateCredentials(dir)
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "program")
	write := func(text string) {
		if err := os.WriteFile(program+".new", []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(program+".new", program); err != nil {
			t.Fatal(err)
		}
	}
	write("one")
	synctest.Test(t, func(t *testing.T) {
		p := &Process{Credentials: creds, Program: program, Command: "obey-voice", Conversations: func() []host.Conversation { return nil }}
		if err := p.Claim(); err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		restarts := 0
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go p.Watch(ctx, func() { restarts++ })
		p.mu.Lock()
		p.code = &madeCode{"1", time.Now().Add(time.Minute)}
		p.mu.Unlock()
		time.Sleep(4 * checkEvery)
		synctest.Wait()
		if restarts != 0 || p.status().Updated {
			t.Fatal("updated without an update")
		}
		write("two, which is longer")
		time.Sleep(4 * checkEvery)
		synctest.Wait()
		if restarts != 0 || !p.status().Updated {
			t.Fatalf("%d restarts with a code waiting, updated %v", restarts, p.status().Updated)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if restarts == 0 {
			t.Fatal("not restarted once the code expired")
		}
	})
}

func TestProgramIsNamedAsTheShellFindsIt(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if got, err := Program("obey-voice"); err != nil || got != exe {
		t.Fatalf("%s, %v", got, err)
	}
	named := filepath.Join(bin, "obey-voice")
	if err := os.Symlink(exe, named); err != nil {
		t.Fatal(err)
	}
	if got, err := Program("obey-voice"); err != nil || got != named {
		t.Fatalf("%s, %v", got, err)
	}
}

func TestLabelsAreOnePerConfigDirectory(t *testing.T) {
	a, b := label(t.TempDir()), label(t.TempDir())
	if a == b || a == "obey-voice-host" {
		t.Errorf("%q and %q", a, b)
	}
}
