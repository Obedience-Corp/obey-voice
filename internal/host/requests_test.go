//go:build !windows

package host

import (
	"context"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Obedience-Corp/obey-voice/internal/netapi"
)

func (r *running) requests() *Requests { return r.opts.Requests }

func (r *running) attended(t *testing.T) func() {
	t.Helper()
	leave := r.requests().Attend()
	t.Cleanup(leave)
	return leave
}

func (r *running) asks(t *testing.T, name string) *Asked {
	t.Helper()
	asked, err := Ask(t.Context(), r.address, r.creds.Fingerprint[:16], name)
	if err != nil {
		t.Fatal(err)
	}
	return asked
}

// shown is the request as the person at the host sees it.
func (r *running) shown(t *testing.T) Request {
	t.Helper()
	var now *Request
	eventually(t, "a request is shown", func() bool { now = r.requests().Now(); return now != nil })
	return *now
}

func eventually(t *testing.T, what string, is func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !is(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("it never came to: %s", what)
		}
	}
}

func (r *running) nobodyAdded(t *testing.T) {
	t.Helper()
	devices, err := netapi.PairedDevices(r.creds.Dir)
	if err != nil || len(devices) != 0 || len(r.creds.ListDevices()) != 0 {
		t.Fatalf("stored without being allowed: %+v, %v", devices, err)
	}
	if grants, _ := grantsIn(r.creds.Dir); len(grants) != 0 {
		t.Fatalf("grants without a device: %v", grants)
	}
}

type outcome struct {
	known Known
	err   error
}

func waits(t *testing.T, a *Asked) chan outcome {
	done := make(chan outcome, 1)
	go func() { known, err := a.Wait(t.Context()); done <- outcome{known, err} }()
	return done
}

func result(t *testing.T, done chan outcome) outcome {
	t.Helper()
	select {
	case o := <-done:
		return o
	case <-time.After(10 * time.Second):
		t.Fatal("the device still waits")
	}
	return outcome{}
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if refusal, ok := errors.AsType[*Refusal](err); !ok || refusal.Code != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}

func TestADeviceAsksAndIsAllowedOnce(t *testing.T) {
	r := start(t)
	r.attended(t)
	asked := r.asks(t, "  the\x1b[2J \u202epocket\n"+strings.Repeat("x", 60))
	now := r.shown(t)
	if now.Digits != asked.Digits || len(now.Digits) != 6 {
		t.Fatalf("the host shows %q and the device %q", now.Digits, asked.Digits)
	}
	if want := "the [2J pocket"; !strings.HasPrefix(now.Name, want) || len([]rune(now.Name)) != 40 {
		t.Errorf("the name is shown as %q", now.Name)
	}
	r.nobodyAdded(t)

	done := waits(t, asked)
	if err := r.requests().Answer(t.Context(), "another", true); !errors.Is(err, ErrNotAsking) {
		t.Fatalf("an answer to another request: %v", err)
	}
	r.nobodyAdded(t)
	if err := r.requests().Answer(t.Context(), now.ID, true); err != nil {
		t.Fatal(err)
	}
	o := result(t, done)
	if o.err != nil || o.known.Name != "desk" || o.known.Fingerprint() != r.creds.Fingerprint {
		t.Fatalf("%+v, %v", o.known, o.err)
	}
	if _, err := client(t, o.known).Conversations(t.Context()); err != nil {
		t.Fatalf("allowed, and refused: %v", err)
	}
	if e := <-r.events; e.What != Added || e.Device.ID != o.known.DeviceID {
		t.Errorf("event %+v", e)
	}
	if err := r.requests().Answer(t.Context(), now.ID, true); !errors.Is(err, ErrNotAsking) {
		t.Errorf("allowed twice: %v", err)
	}
	if devices := r.creds.ListDevices(); len(devices) != 1 {
		t.Errorf("%d devices", len(devices))
	}
}

// Someone in between passes every message on, unchanged. They have to use a
// certificate of their own, and that alone makes the digits differ.
func TestSomeoneInBetweenGetsOtherDigits(t *testing.T) {
	r := start(t)
	r.attended(t)
	between := pretender(t, func(ctx context.Context, device *websocket.Conn) {
		to, _, err := websocket.Dial(ctx, "wss://"+r.address+"/v1/ask", &websocket.DialOptions{HTTPClient: trusting(t, r.creds)})
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = to.CloseNow() }()
		// The host speaks first, and then they take turns.
		for from, into := to, device; ; from, into = into, from {
			kind, message, err := from.Read(ctx)
			if err != nil || into.Write(ctx, kind, message) != nil {
				return
			}
		}
	})
	asked, err := Ask(t.Context(), between.address, "", "pocket")
	if err != nil {
		t.Fatal(err)
	}
	if now := r.shown(t); now.Digits == asked.Digits {
		t.Fatalf("both ends show %s with someone in between", now.Digits)
	}
	// The one the device was looking for has another certificate.
	if _, err := Ask(t.Context(), between.address, r.creds.Fingerprint[:16], "pocket"); !errors.Is(err, ErrOtherComputer) {
		t.Fatalf("a host with another certificate than it announced: %v", err)
	}
}

func TestEveryValueChangesTheDigits(t *testing.T) {
	cert, host, device := []byte("certificate"), newNumber(), newNumber()
	base := digitsFor(cert, host, device, "pocket")
	if base != digitsFor(cert, host, device, "pocket") {
		t.Fatal("the same values give other digits")
	}
	for name, other := range map[string]string{
		"certificate":   digitsFor([]byte("certificatf"), host, device, "pocket"),
		"host number":   digitsFor(cert, newNumber(), device, "pocket"),
		"device number": digitsFor(cert, host, newNumber(), "pocket"),
		"name":          digitsFor(cert, host, device, "pockeu"),
		"swapped":       digitsFor(cert, device, host, "pocket"),
	} {
		if other == base {
			t.Errorf("another %s gives the same digits", name)
		}
	}
	if !opens(commitment(host), host) || opens(commitment(host), device) || opens(commitment(host[:8]), host[:8]) {
		t.Error("a commitment opens to what it was not made for, or not to what it was")
	}
}

func TestAHostThatChangesItsNumberIsRefused(t *testing.T) {
	for name, reveal := range map[string]func(own, device []byte) []byte{
		"chosen after the device's": func(_, _ []byte) []byte { return newNumber() },
		"the device's own":          func(_, device []byte) []byte { return device },
		"cut short":                 func(own, _ []byte) []byte { return own[:16] },
		"none":                      func(_, _ []byte) []byte { return nil },
	} {
		t.Run(name, func(t *testing.T) {
			p := pretender(t, func(ctx context.Context, ws *websocket.Conn) {
				own := newNumber()
				_ = tell(ctx, ws, askMessage{Commitment: commitment(own)})
				theirs, err := hear(ctx, ws, askStep)
				if err != nil {
					return
				}
				_ = tell(ctx, ws, askMessage{Number: reveal(own, theirs.Number)})
				_, _ = hear(ctx, ws, askStep)
			})
			if asked, err := Ask(t.Context(), p.address, "", "pocket"); !errors.Is(err, ErrTampered) {
				t.Fatalf("%+v, %v", asked, err)
			}
		})
	}
}

// What was sent before is no use again: the host's number is new each time.
func TestAReplayedRequestGetsOtherDigits(t *testing.T) {
	r := start(t)
	r.attended(t)
	number := newNumber()
	var digits []string
	for range 2 {
		ws := r.raw(t)
		if _, err := hear(t.Context(), ws, askStep); err != nil {
			t.Fatal(err)
		}
		if err := tell(t.Context(), ws, askMessage{Number: number, DeviceName: "pocket"}); err != nil {
			t.Fatal(err)
		}
		digits = append(digits, r.shown(t).Digits)
		_ = ws.CloseNow()
		eventually(t, "it is no longer shown", func() bool { return r.requests().idle() })
	}
	if digits[0] == digits[1] {
		t.Errorf("twice %s", digits[0])
	}
}

func TestRequestsThatAreNotTaken(t *testing.T) {
	r := start(t)
	ask := func() error {
		_, err := Ask(t.Context(), r.address, "", "pocket")
		return err
	}
	wantCode(t, ask(), CodeNotOpen)
	leave := r.attended(t)
	first := r.asks(t, "tablet")
	wantCode(t, ask(), CodeAskedAlready)
	if now := r.shown(t); now.Name != "tablet" {
		t.Fatalf("the second took the place of the first: %+v", now)
	}
	// Leaving ends the one that is shown, and it takes no more.
	done := waits(t, first)
	leave()
	wantCode(t, result(t, done).err, CodeNotOpen)
	eventually(t, "it is over", r.requests().idle)
	wantCode(t, ask(), CodeNotOpen)
	r.nobodyAdded(t)
}

func TestOneScreenOfTwoStaysOpen(t *testing.T) {
	r := start(t)
	one, _ := r.attended(t), r.attended(t)
	r.asks(t, "pocket")
	one()
	one()
	if r.shown(t).Name != "pocket" {
		t.Fatal("one screen closing ended it for the other")
	}
}

func TestRequestsThatEndWithoutBeingAllowed(t *testing.T) {
	for name, test := range map[string]struct {
		end  func(r *running, cancel func(), id string)
		code string // "" where there is nobody left to tell
	}{
		"not allowed": {func(r *running, _ func(), id string) {
			if err := r.requests().Answer(context.Background(), id, false); err != nil {
				panic(err)
			}
		}, CodeDeclined},
		"cancelled":    {func(_ *running, cancel func(), _ string) { cancel() }, ""},
		"expired":      {func(*running, func(), string) {}, CodeExpired},
		"host stopped": {func(r *running, _ func(), _ string) { r.stop() }, CodeStopping},
	} {
		t.Run(name, func(t *testing.T) {
			r := start(t)
			r.attended(t)
			if name == "expired" {
				r.requests().wait = 300 * time.Millisecond
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			asked, err := Ask(ctx, r.address, "", "pocket")
			if err != nil {
				t.Fatal(err)
			}
			id := r.shown(t).ID
			done := waits(t, asked)
			test.end(r, cancel, id)
			o := result(t, done)
			if o.err == nil || o.known.Token != "" {
				t.Fatalf("added: %+v", o.known)
			}
			if test.code != "" {
				wantCode(t, o.err, test.code)
			}
			eventually(t, "it is over", r.requests().idle)
			if r.requests().Now() != nil {
				t.Error("still shown")
			}
			if err := r.requests().Answer(t.Context(), id, true); !errors.Is(err, ErrNotAsking) {
				t.Errorf("allowed after it was over: %v", err)
			}
			r.nobodyAdded(t)
		})
	}
}

// The key is on its way as the device goes: nothing may be left allowed.
func TestADeviceThatNeverTookItsKeyIsForgotten(t *testing.T) {
	r := start(t)
	r.attended(t)
	ws := r.raw(t)
	if _, err := hear(t.Context(), ws, askStep); err != nil {
		t.Fatal(err)
	}
	if err := tell(t.Context(), ws, askMessage{Number: newNumber(), DeviceName: "pocket"}); err != nil {
		t.Fatal(err)
	}
	id := r.shown(t).ID
	answer := make(chan error, 1)
	go func() { answer <- r.requests().Answer(t.Context(), id, true) }()
	for {
		message, err := hear(t.Context(), ws, askStep)
		if err != nil {
			t.Fatal(err)
		}
		if message.Paired != nil {
			break
		}
	}
	_ = ws.CloseNow()
	if err := <-answer; !errors.Is(err, ErrNotAsking) {
		t.Fatalf("the person was told %v", err)
	}
	if devices, err := netapi.PairedDevices(r.creds.Dir); err != nil || len(devices) != 0 {
		t.Fatalf("left behind: %+v, %v", devices, err)
	}
}

func TestMalformedRequestsAreNeverShown(t *testing.T) {
	r := start(t)
	r.attended(t)
	for name, message := range map[string]askMessage{
		"no name":      {Number: newNumber()},
		"a blank name": {Number: newNumber(), DeviceName: " \x00\n"},
		"short number": {Number: []byte{1}, DeviceName: "pocket"},
		"no number":    {DeviceName: "pocket"},
	} {
		ws := r.raw(t)
		if _, err := hear(t.Context(), ws, askStep); err != nil {
			t.Fatal(err)
		}
		if err := tell(t.Context(), ws, message); err != nil {
			t.Fatal(err)
		}
		if answer, err := hear(t.Context(), ws, askStep); err != nil || answer.Refusal == nil {
			t.Errorf("%s: %+v, %v", name, answer, err)
		}
		if r.requests().Now() != nil {
			t.Errorf("%s: shown", name)
		}
		_ = ws.CloseNow()
		eventually(t, "it is over", r.requests().idle)
	}
	r.nobodyAdded(t)
}

func TestAskingIsLimited(t *testing.T) {
	r := start(t)
	leave := r.attended(t)
	leave()
	for range 3 * asksAMinute {
		// Nobody is looking: these are not tries at any digits.
		if _, refusal := r.requests().begin(nil); refusal.Code != CodeNotOpen {
			t.Fatal(refusal)
		}
	}
	r.attended(t)
	for range asksAMinute {
		a, refusal := r.requests().begin(nil)
		if refusal != nil {
			t.Fatal(refusal)
		}
		r.requests().finish(a)
	}
	_, err := Ask(t.Context(), r.address, "", "pocket")
	wantRefusal(t, err, http.StatusTooManyRequests, "")
}

func TestAnOlderHostNeedsACode(t *testing.T) {
	p := pretender(t, nil)
	if _, err := Ask(t.Context(), p.address, "", "pocket"); !errors.Is(err, ErrOlderHost) {
		t.Fatal(err)
	}
}

func TestAnUpdateWaitsForTheOneThatAsks(t *testing.T) {
	r := start(t)
	r.attended(t)
	asked := r.asks(t, "pocket")
	if r.RefuseIfIdle() {
		t.Fatal("it would restart under a request")
	}
	_ = asked.ws.CloseNow()
	eventually(t, "it is over", r.requests().idle)
	if !r.RefuseIfIdle() {
		t.Fatal("it never restarts")
	}
	_, err := Ask(t.Context(), r.address, "", "pocket")
	wantCode(t, err, CodeStopping)
}

func TestDisconnectClosesWindowsUntilThePersonGoesBack(t *testing.T) {
	r := start(t)
	laptop, known := r.granted(t, "laptop")
	tablet, _ := r.granted(t, "tablet")
	id, link := open(t, laptop, StartRequest{})
	sound, err := laptop.Link(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer sound.Close()
	_, other := open(t, tablet, StartRequest{})
	if cut := r.Disconnect(known.DeviceID); cut != 1 {
		t.Fatalf("%d conversations had a window", cut)
	}
	for _, l := range []net.Conn{link, sound} {
		_ = l.SetReadDeadline(time.Now().Add(5 * time.Second))
		if n, err := l.Read(make([]byte, 1)); err == nil {
			t.Fatalf("still connected: %d", n)
		}
	}
	// A window that reconnects by itself is refused, however often it tries.
	for range 3 {
		_, err = laptop.Link(t.Context(), id)
		wantRefusal(t, err, http.StatusForbidden, CodeDisconnected)
	}
	if got := say(t, other, "hello"); !strings.HasSuffix(got, ":hello") {
		t.Errorf("the tablet got %q", got)
	}
	// It stays allowed, and the conversation waits.
	list, err := laptop.Conversations(t.Context())
	if err != nil || len(list) != 2 || list[0].ID != id || list[0].Links != 0 {
		t.Fatalf("%+v, %v", list, err)
	}
	if err := tablet.Return(t.Context(), id); err == nil {
		t.Error("another device opened it again")
	}
	if err := laptop.Return(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	back, err := laptop.Link(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer back.Close()
	if got := say(t, back, "back"); got != id+":back" {
		t.Errorf("got %q", got)
	}
	if cut := r.Disconnect("nobody"); cut != 0 {
		t.Errorf("%d", cut)
	}
}

// An older device does not say that its person went back. Its windows have
// given up by then.
func TestAnOlderDeviceIsLetInAfterItsWindowsGaveUp(t *testing.T) {
	c := &conversation{}
	c.disconnect()
	for range 2 {
		if !c.closedHere() {
			t.Fatal("let in at once")
		}
	}
	c.refused = time.Now().Add(-olderReturns - time.Second)
	for range 2 {
		if c.closedHere() {
			t.Error("never let in again")
		}
	}
	c.disconnect()
	if !c.closedHere() {
		t.Error("a second disconnect counts from the first")
	}
}

// raw is a device that speaks for itself.
func (r *running) raw(t *testing.T) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.Dial(t.Context(), "wss://"+r.address+"/v1/ask", &websocket.DialOptions{HTTPClient: trusting(t, r.creds)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	return ws
}

func trusting(t *testing.T, creds *netapi.Credentials) *http.Client {
	t.Helper()
	known := certificateOf(creds)
	cert, err := known.certificate()
	if err != nil {
		t.Fatal(err)
	}
	c, err := clientFor(cert)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// pretender is a server with a certificate of its own that answers /v1/ask, or
// is an older host with nil.
func pretender(t *testing.T, answer func(context.Context, *websocket.Conn)) *running {
	t.Helper()
	creds, err := netapi.LoadOrCreateCredentials(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	listeners, err := netapi.Listen([]string{"127.0.0.1:0"}, false)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/pair", http.NotFound)
	if answer != nil {
		mux.HandleFunc("GET /v1/ask", func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = ws.CloseNow() }()
			answer(t.Context(), ws)
		})
	}
	server := &http.Server{Handler: mux, TLSConfig: creds.TLSConfig()}
	go func() { _ = server.ServeTLS(listeners[0], "", "") }()
	t.Cleanup(func() { _ = server.Close() })
	return &running{creds: creds, address: listeners[0].Addr().String()}
}

func certificateOf(creds *netapi.Credentials) Known {
	return Known{Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: creds.Certificate.Certificate[0]}))}
}

func grantsIn(dir string) ([]string, error) {
	return filepath.Glob(filepath.Join(dir, string(netapi.PermitFull), "*"))
}

func TestStoredFingerprintIsTheOneInUse(t *testing.T) {
	r := start(t)
	if got := netapi.StoredFingerprint(r.creds.Dir); got != r.creds.Fingerprint {
		t.Errorf("%s, not %s", got, r.creds.Fingerprint)
	}
	if got := netapi.StoredFingerprint(t.TempDir()); got != "" {
		t.Errorf("none has %q", got)
	}
}
