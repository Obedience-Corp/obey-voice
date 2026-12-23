//go:build !windows

package hostctl

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
)

// serving is a host whose control answers for a real server.
func serving(t *testing.T) (*Host, *Process, string) {
	t.Helper()
	h := New(t.TempDir(), "obey-voice", "/opt/obey-voice")
	creds, err := netapi.LoadOrCreateCredentials(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	requests := host.NewRequests()
	server := host.New(host.Options{Credentials: creds, Name: "desk", Requests: requests, Claims: host.Claims{Dir: t.TempDir()}})
	listeners, err := netapi.Listen([]string{"127.0.0.1:0"}, false)
	if err != nil {
		t.Fatal(err)
	}
	p := &Process{Credentials: creds, Name: "desk", Requests: requests, Disconnect: server.Disconnect, Conversations: server.Conversations, Stop: func() {}}
	if err := p.Claim(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if err := p.Serve(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = server.Serve(ctx, listeners...); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return h, p, listeners[0].Addr().String()
}

func until(t *testing.T, h *Host, what string, is func(Status) bool) Status {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if s := status(t, h); is(s) {
			return s
		} else if time.Now().After(deadline) {
			t.Fatalf("never %s: %+v", what, s)
		}
	}
}

func TestRequestsAreTakenOnlyWhileAScreenIsOpen(t *testing.T) {
	h, p, address := serving(t)
	ask := func() (*host.Asked, error) { return host.Ask(t.Context(), address, "", "pocket") }
	if _, err := ask(); err == nil {
		t.Fatal("taken with no screen open")
	}
	screen, leave := context.WithCancel(t.Context())
	left := make(chan struct{})
	go func() { h.Attend(screen); close(left) }()
	var asked *host.Asked
	for deadline := time.Now().Add(5 * time.Second); asked == nil; time.Sleep(10 * time.Millisecond) {
		if asked, _ = ask(); asked == nil && time.Now().After(deadline) {
			t.Fatal("not taken with a screen open")
		}
	}
	s := until(t, h, "shown", func(s Status) bool { return s.Request != nil })
	if s.Request.Digits != asked.Digits || s.Request.Name != "pocket" || s.Nearby || s.InUse() != "Off" && s.InUse() != "On · pocket asks" {
		t.Fatalf("%+v, %q", s.Request, s.InUse())
	}
	p.SetNearby(true, "")
	until(t, h, "nearby", func(s Status) bool { return s.Nearby })

	// The program with the screen is gone, and the request with it.
	leave()
	<-left
	until(t, h, "over", func(s Status) bool { return s.Request == nil })
	if _, err := asked.Wait(t.Context()); err == nil {
		t.Fatal("let in by nobody")
	}
	if err := h.Answer(t.Context(), s.Request.ID, true); !errors.Is(err, host.ErrNotAsking) {
		t.Fatalf("answered after it was over: %v", err)
	}
	if s := status(t, h); len(s.Devices) != 0 {
		t.Fatalf("%+v", s.Devices)
	}
}

func TestAllowingAddsTheDeviceAtOnce(t *testing.T) {
	h, _, address := serving(t)
	go h.Attend(t.Context())
	var asked *host.Asked
	for deadline := time.Now().Add(5 * time.Second); asked == nil; time.Sleep(10 * time.Millisecond) {
		if asked, _ = host.Ask(t.Context(), address, "", "pocket"); asked == nil && time.Now().After(deadline) {
			t.Fatal("not taken")
		}
	}
	id := until(t, h, "shown", func(s Status) bool { return s.Request != nil }).Request.ID
	let := make(chan error, 1)
	go func() { _, err := asked.Wait(t.Context()); let <- err }()
	if err := h.Answer(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	if err := <-let; err != nil {
		t.Fatal(err)
	}
	s := status(t, h)
	if len(s.Devices) != 1 || !s.Devices[0].Allowed || s.Devices[0].Name != "pocket" {
		t.Fatalf("%+v", s.Devices)
	}
	if closed, err := h.Disconnect(t.Context(), s.Devices[0].ID); err != nil || closed != 0 {
		t.Errorf("disconnecting one with no window: %d, %v", closed, err)
	}
}

func TestAHostOfAnOlderVersionSaysSo(t *testing.T) {
	h, _ := newHost(t)
	if err := h.TurnOn(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Disconnect(t.Context(), "1"); !errors.Is(err, ErrOlder) {
		t.Error(err)
	}
	if err := h.Answer(t.Context(), "1", true); !errors.Is(err, ErrOlder) {
		t.Error(err)
	}
}

func TestInUseSaysWhoIsConnected(t *testing.T) {
	d := func(name string, on bool) Device { return Device{Name: name, Connected: on} }
	for want, s := range map[string]Status{
		"":                                 {},
		"Off":                              {Supported: true},
		"On":                               {On: true, Devices: []Device{d("pocket", false)}},
		"On · pocket connected":            {On: true, Devices: []Device{d("pocket", true), d("tablet", false)}},
		"On · pocket and 2 more connected": {On: true, Devices: []Device{d("pocket", true), d("tablet", true), d("tv", true)}},
	} {
		if got := s.InUse(); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
