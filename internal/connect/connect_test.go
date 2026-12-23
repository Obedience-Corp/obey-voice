//go:build !windows

package connect

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
)

// TestMain is also the process of a conversation, which says nothing.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "conversation" {
		_ = os.MkdirAll(filepath.Dir(os.Args[2]), 0o700)
		listener, err := net.Listen("unix", os.Args[2])
		if err != nil {
			os.Exit(1)
		}
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				go func() { _, _ = io.Copy(io.Discard, conn) }()
			}
		}()
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type desk struct {
	creds   *netapi.Credentials
	address string
	stop    func()

	requests *host.Requests
}

func (d *desk) request(t *testing.T) host.Request {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if now := d.requests.Now(); now != nil {
			return *now
		}
		if time.Now().After(deadline) {
			t.Fatal("no request is shown")
		}
	}
}

func (d *desk) serve(t *testing.T, bind string) {
	t.Helper()
	d.requests = host.NewRequests()
	server := host.New(host.Options{
		Requests:    d.requests,
		Credentials: d.creds, Name: "desk", Program: "obey-voice",
		Claims:  host.Claims{Dir: filepath.Join(d.creds.Dir, "open")},
		Command: func(s host.Spec) *exec.Cmd { return exec.Command(os.Args[0], "conversation", s.Socket) },
		Latest:  func() string { return "newest" },
		Saved:   func(string) error { return nil },
		List: func() []host.Saved {
			return []host.Saved{{ID: "newest", Title: "Garden plans", Turns: 4}, {ID: "older", Title: "A trip", Turns: 2}}
		},
		WorkDir: func(string) error { return nil },
		On:      func(host.Event) {},
	})
	listeners, err := netapi.Listen([]string{bind}, false)
	if err != nil {
		t.Fatal(err)
	}
	d.address = listeners[0].Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = server.Serve(ctx, listeners...); close(done) }()
	d.stop = func() { cancel(); <-done }
	t.Cleanup(d.stop)
}

func newDesk(t *testing.T) *desk {
	t.Helper()
	creds, err := netapi.LoadOrCreateCredentials(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := &desk{creds: creds}
	d.serve(t, "127.0.0.1:0")
	return d
}

func (d *desk) code(t *testing.T) string {
	t.Helper()
	pairing, err := d.creds.RefreshPairingCode()
	if err != nil {
		t.Fatal(err)
	}
	code, err := host.JoinCode(pairing.Code, d.creds.Fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func (d *desk) allow(t *testing.T, on bool) {
	t.Helper()
	devices, err := netapi.PairedDevices(d.creds.Dir)
	if err != nil || len(devices) != 1 {
		t.Fatalf("%d devices, %v", len(devices), err)
	}
	if err := netapi.PermitFull.Set(d.creds.Dir, devices[0].ID, on); err != nil {
		t.Fatal(err)
	}
}

// computers never search the real network.
func computers(t *testing.T) *Computers {
	c := New(t.TempDir())
	c.find = func(context.Context, string) string { return "" }
	c.browse = func(ctx context.Context, _ func(netapi.NearbyHost)) error { <-ctx.Done(); return nil }
	return c
}

func wantKind(t *testing.T, err error, kind Kind) {
	t.Helper()
	if why, ok := errors.AsType[*Error](err); !ok || why.Kind != kind {
		t.Fatalf("got %v (%+v), want %s", err, why, kind)
	}
}

func TestPairWaitUseAndForget(t *testing.T) {
	d, c := newDesk(t), computers(t)
	to, err := c.Pair(t.Context(), d.address, d.code(t), "laptop")
	if err != nil || to.Name != "desk" || to.Address != d.address {
		t.Fatalf("%+v, %v", to, err)
	}
	if got := c.DeviceName(); got != "laptop" {
		t.Errorf("the name to offer next time is %q", got)
	}
	_, err = c.Look(t.Context(), to.ID)
	wantKind(t, err, NotAllowed)

	allowed := make(chan error, 1)
	go func() { allowed <- c.WaitAllowed(t.Context(), to.ID) }()
	d.allow(t, true)
	select {
	case err := <-allowed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting after it was allowed")
	}

	opened, err := c.Start(t.Context(), to.ID, host.StartRequest{Text: true})
	if err != nil {
		t.Fatal(err)
	}
	link, err := opened.Link(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	there, err := c.Look(t.Context(), to.ID)
	if err != nil || len(there.Open) != 1 || len(there.Saved) != 2 || there.Saved[0].Title != "Garden plans" {
		t.Fatalf("%+v, %v", there, err)
	}
	if _, left := there.Left(false); left {
		t.Error("a conversation with a window open counts as left")
	}
	_ = link.Close()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if there, err = c.Look(t.Context(), to.ID); err != nil {
			t.Fatal(err)
		}
		if one, left := there.Left(false); left && one.ID == opened.ID {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not left: %+v", there.Open)
		}
	}
	if _, left := there.Left(true); left {
		t.Error("a typed only conversation is offered to a device with sound")
	}
	if _, err := c.Return(t.Context(), to.ID, opened.ID); err != nil {
		t.Fatal(err)
	}
	_, err = c.Return(t.Context(), to.ID, "gone")
	wantKind(t, err, Ended)

	d.allow(t, false)
	_, err = c.Look(t.Context(), to.ID)
	wantKind(t, err, NotAllowed)

	if err := c.Forget(to.ID); err != nil {
		t.Fatal(err)
	}
	if known, err := c.List(); err != nil || len(known) != 0 {
		t.Fatalf("%+v, %v", known, err)
	}
	_, err = c.Look(t.Context(), to.ID)
	wantKind(t, err, Unknown)
}

func TestPairingRefusals(t *testing.T) {
	d, c := newDesk(t), computers(t)
	used := d.code(t)
	if _, err := c.Pair(t.Context(), d.address, used, "laptop"); err != nil {
		t.Fatal(err)
	}
	_, err := c.Pair(t.Context(), d.address, used, "laptop")
	wantKind(t, err, BadCode)
	_, err = c.Pair(t.Context(), d.address, "482913", "laptop")
	wantKind(t, err, BadForm)
	_, err = c.Pair(t.Context(), "not an address", d.code(t), "laptop")
	wantKind(t, err, BadForm)
	other := newDesk(t)
	_, err = c.Pair(t.Context(), other.address, d.code(t), "laptop")
	wantKind(t, err, OtherComputer)
	d.stop()
	_, err = c.Pair(t.Context(), d.address, d.code(t), "laptop")
	wantKind(t, err, Unreachable)
}

// A computer that changed its address is found again, and pairing again does
// not list it twice.
func TestAComputerThatMoved(t *testing.T) {
	d, c := newDesk(t), computers(t)
	to, err := c.Pair(t.Context(), d.address, d.code(t), "laptop")
	if err != nil {
		t.Fatal(err)
	}
	d.allow(t, true)
	d.stop()
	_, err = c.Look(t.Context(), to.ID)
	wantKind(t, err, Unreachable)

	before := d.address
	for d.address == before {
		d.stop()
		d.serve(t, "127.0.0.1:0")
	}
	searches := 0
	c.find = func(context.Context, string) string { searches++; return d.address }
	if _, err = c.Look(t.Context(), to.ID); err == nil || searches != 0 {
		t.Fatalf("searched %d times just after the last, %v", searches, err)
	}
	clear(c.looked)
	there, err := c.Look(t.Context(), to.ID)
	if err != nil || there.Computer.Address != d.address || there.Computer.ID != to.ID {
		t.Fatalf("%+v, %v", there.Computer, err)
	}
	if _, err := c.Pair(t.Context(), "localhost"+d.address[strings.LastIndex(d.address, ":"):], d.code(t), "laptop"); err != nil {
		t.Fatal(err)
	}
	if known, err := c.List(); err != nil || len(known) != 1 {
		t.Fatalf("%+v, %v", known, err)
	}
}

func TestParsePairing(t *testing.T) {
	const code = "482913-ABCD-EFGH-JKMN-PQRS"
	if !host.IsCode(code) {
		t.Fatal("the example is no code")
	}
	for text, want := range map[string][2]string{
		"obey-voice connect 192.0.2.7 --code " + code:            {"192.0.2.7", code},
		"/opt/bin/obey-voice connect 192.0.2.7:9 --code=" + code: {"192.0.2.7:9", code},
		"`obey-voice connect desk.local --code " + code + "`\n":  {"desk.local", code},
		"192.0.2.7 " + code: {"192.0.2.7", code},
		"192.0.2.7":         {"192.0.2.7", ""},
		"  " + code + " ":   {"", code},
		"":                  {"", ""},
	} {
		if address, got := ParsePairing(text); address != want[0] || got != want[1] {
			t.Errorf("%q: %q %q, want %q", text, address, got, want)
		}
	}
}

// What a window is told when it cannot go on has to stop it from trying, and
// a host that is only busy or restarting must not.
func TestExplainStopsOnlyWhatIsFinal(t *testing.T) {
	command := "obey-voice host devices grant 0123456789abcdef"
	for _, test := range []struct {
		err   error
		final bool
		kind  Kind
	}{
		{&host.Refusal{Status: http.StatusForbidden, Code: host.CodeNotGranted, Command: command}, true, NotAllowed},
		{&host.Refusal{Status: http.StatusUnauthorized, Code: host.CodeUnpaired}, true, Unpaired},
		{&host.Refusal{Status: http.StatusNotFound, Code: host.CodeNoConversation}, true, Ended},
		{&host.Refusal{Status: http.StatusConflict, Code: host.CodeOpenElsewhere, Message: "it is open on tablet"}, true, OpenElsewhere},
		{&host.Refusal{Status: http.StatusTooManyRequests}, false, Busy},
		{&host.Refusal{Status: http.StatusServiceUnavailable}, false, Busy},
		{host.ErrOtherComputer, false, OtherComputer},
		{errors.New("no route to host"), false, Unreachable},
	} {
		got, ok := errors.AsType[*Error](explain(test.err, "desk"))
		if !ok || got.Kind != test.kind || got.Final() != test.final || got.Message == "" {
			t.Errorf("%v: %+v", test.err, got)
		}
		if test.kind == NotAllowed && got.Command != command {
			t.Errorf("the command that allows it is %q", got.Command)
		}
	}
}
