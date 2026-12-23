//go:build !windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/connect"
	hosts "github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
	"github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
)

// TestMain is also the process of a conversation on the other computer.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "conversation" {
		if err := converse(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// talk is a chat that shows each action it is sent as a notice, and repeats
// what is said to it.
type talk struct {
	mu     sync.Mutex
	server *agentlink.Server
	state  tui.DesktopState
	over   chan struct{}
}

func (c *talk) Send(msg tea.Msg) {
	action, ok := msg.(tui.DesktopAction)
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch action.Kind {
	case "quit":
		close(c.over)
		return
	case "text":
		c.state.Turns = append(c.state.Turns,
			tui.DesktopTurn{Role: "user", Content: action.Text},
			tui.DesktopTurn{Role: "assistant", Content: "You said " + action.Text})
	default:
		c.state.Notices = append(c.state.Notices, fmt.Sprintf("%s %q %v paths=%d image=%d",
			action.Kind, action.Text, action.Enabled, len(action.Paths), len(action.Image)))
	}
	if c.server != nil {
		c.server.State(c.state)
	}
}

func converse(socket string) error {
	c := &talk{over: make(chan struct{})}
	c.state.Name = "Mira"
	server, err := agentlink.ListenAt(context.Background(), socket, "Obey Voice", c, nil)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.server = server
	server.State(c.state)
	c.mu.Unlock()
	gone := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(gone) }()
	select {
	case <-c.over:
		server.End(agentlink.Ended{Saved: "kept"})
		for range 100 {
			if server.Told() {
				time.Sleep(50 * time.Millisecond)
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	case <-gone:
	}
	server.Close()
	return nil
}

// wire is the network to the other computer, which can be cut.
type wire struct {
	net.Listener
	to string

	mu     sync.Mutex
	down   bool
	silent bool
	conns  []net.Conn
}

func newWire(t *testing.T, to string) *wire {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	w := &wire{Listener: listener, to: to}
	t.Cleanup(func() { _ = listener.Close(); w.cut() })
	go func() {
		for {
			near, err := listener.Accept()
			if err != nil {
				return
			}
			w.join(near)
		}
	}()
	return w
}

func (w *wire) join(near net.Conn) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.silent {
		w.conns = append(w.conns, near)
		return
	}
	far, err := net.Dial("tcp", w.to)
	if w.down || err != nil {
		_ = near.Close()
		if err == nil {
			_ = far.Close()
		}
		return
	}
	w.conns = append(w.conns, near, far)
	for _, pair := range [][2]net.Conn{{near, far}, {far, near}} {
		go func() {
			_, _ = io.Copy(pair[0], pair[1])
			_ = pair[0].Close()
			_ = pair[1].Close()
		}()
	}
}

func (w *wire) cut() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.down = true
	for _, c := range w.conns {
		_ = c.Close()
	}
	w.conns = nil
}

// hush cuts it and answers nothing from then on, as a computer that has gone.
func (w *wire) hush() {
	w.mu.Lock()
	w.silent = true
	w.mu.Unlock()
	w.cut()
	w.mend()
}

func (w *wire) mend() { w.mu.Lock(); w.down = false; w.mu.Unlock() }

// other is another computer that hosts, seen from an app's bridge.
type other struct {
	creds *netapi.Credentials
	wire  *wire

	server   *hosts.Server
	requests *hosts.Requests
}

func newOther(t *testing.T) *other {
	t.Helper()
	creds, err := netapi.LoadOrCreateCredentials(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	requests := hosts.NewRequests()
	server := hosts.New(hosts.Options{
		Requests:    requests,
		Credentials: creds, Name: "Studio", Program: "obey-voice",
		Claims:  hosts.Claims{Dir: filepath.Join(creds.Dir, "open")},
		Command: func(s hosts.Spec) *exec.Cmd { return exec.Command(os.Args[0], "conversation", s.Socket) },
		Latest:  func() string { return "newest" },
		Saved:   func(string) error { return nil },
		List:    func() []hosts.Saved { return []hosts.Saved{{ID: "newest", Title: "Garden plans", Turns: 4}} },
		WorkDir: func(string) error { return nil },
		On:      func(hosts.Event) {},
	})
	listeners, err := netapi.Listen([]string{"127.0.0.1:0"}, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = server.Serve(ctx, listeners...); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return &other{creds: creds, wire: newWire(t, listeners[0].Addr().String()), server: server, requests: requests}
}

func (d *other) code(t *testing.T) string {
	t.Helper()
	pairing, err := d.creds.RefreshPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	code, err := hosts.JoinCode(pairing.Code, d.creds.Fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func (d *other) allow(t *testing.T, on bool) {
	t.Helper()
	devices, err := netapi.PairedDevices(d.creds.Dir)
	if err != nil || len(devices) != 1 {
		t.Fatalf("%d devices, %v", len(devices), err)
	}
	if err := netapi.PermitFull.Set(d.creds.Dir, devices[0].ID, on); err != nil {
		t.Fatal(err)
	}
}

// app is the desktop app's end of its bridge.
type app struct {
	t    *testing.T
	in   *io.PipeWriter
	out  *eventWriter
	next uint64
	done chan struct{}
}

// newApp runs a bridge with no computers and no host of its own.
func newApp(t *testing.T, h *host) *app {
	t.Helper()
	fakeInstall(t)
	if h.computers == nil {
		h.computers = connect.New(t.TempDir())
	}
	reader, writer := io.Pipe()
	a := &app{t: t, in: writer, out: &eventWriter{messages: make(chan map[string]any, 4096)}, done: make(chan struct{})}
	go func() {
		defer close(a.done)
		_ = h.serve(context.Background(), reader, a.out, obeyCatalog)
	}()
	t.Cleanup(a.quit)
	return a
}

func (a *app) quit() {
	_ = a.in.Close()
	select {
	case <-a.done:
	case <-time.After(20 * time.Second):
		a.t.Error("the bridge did not end")
	}
}

func (a *app) ask(method string, args map[string]any) (id uint64) {
	a.t.Helper()
	a.next++
	message := map[string]any{"id": a.next, "method": method}
	for name, value := range args {
		message[name] = value
	}
	line, err := json.Marshal(message)
	if err != nil {
		a.t.Fatal(err)
	}
	if _, err := a.in.Write(append(line, '\n')); err != nil {
		a.t.Fatal(err)
	}
	return a.next
}

// answer is the reply to a request, and what came before it.
func (a *app) answer(id uint64) (result any, problem string) {
	a.t.Helper()
	v := a.out.until(a.t, func(v map[string]any) bool { got, _ := v["id"].(float64); return uint64(got) == id })
	problem, _ = v["error"].(string)
	return v["result"], problem
}

func (a *app) must(method string, args map[string]any) any {
	a.t.Helper()
	result, problem := a.answer(a.ask(method, args))
	if problem != "" {
		a.t.Fatalf("%s: %s", method, problem)
	}
	return result
}

func (a *app) event(name string, match func(data any) bool) any {
	a.t.Helper()
	return a.out.until(a.t, func(v map[string]any) bool {
		return v["event"] == name && (match == nil || match(v["data"]))
	})["data"]
}

func (a *app) state(match func(map[string]any) bool) map[string]any {
	a.t.Helper()
	return a.event("state", func(data any) bool { return match(data.(map[string]any)) }).(map[string]any)
}

// paired is an app allowed to use another computer, and that computer's ID.
func paired(t *testing.T) (*app, *other, string) {
	t.Helper()
	there, a := newOther(t), newApp(t, &host{})
	to := a.must("computer_pair", map[string]any{"address": there.wire.Addr().String(), "code": there.code(t), "text": "Laptop"}).(map[string]any)
	there.allow(t, true)
	return a, there, to["id"].(string)
}

func drawing(t *testing.T, side int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, side, side))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func stored(t *testing.T, data []byte) chatmedia.Ref {
	t.Helper()
	ref, err := chatmedia.DefaultStore().Import("drawing.png", data)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}
