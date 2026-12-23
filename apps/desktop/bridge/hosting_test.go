//go:build !windows

package main

import (
	"errors"
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
)

func TestTheHostScreenIsToldAndRefused(t *testing.T) {
	dir := t.TempDir()
	a := newApp(t, &host{control: func() (*hostctl.Host, error) { return hostctl.New(dir, "obey-voice", "/nowhere/obey-voice"), nil }})
	a.must("host_watch", map[string]any{"enabled": true})
	status := a.event("host", nil).(map[string]any)
	if status["on"] != false || status["name"] == "" || len(status["devices"].([]any)) != 0 {
		t.Fatalf("the status is %v", status)
	}
	if _, problem := a.answer(a.ask("host_code", nil)); problem != hostctl.ErrOff.Error() {
		t.Fatalf("a code while it is off: %q", problem)
	}
	for _, method := range []string{"host_allow", "host_remove"} {
		if _, problem := a.answer(a.ask(method, map[string]any{"device_id": "unknown", "enabled": true})); problem == "" {
			t.Errorf("%s of an unknown device was answered as done", method)
		}
	}
	a.must("host_watch", nil)

	broken := newApp(t, &host{control: func() (*hostctl.Host, error) { return nil, errors.New("no program") }})
	if _, problem := broken.answer(broken.ask("host_watch", map[string]any{"enabled": true})); problem != "no program" {
		t.Fatalf("broken: %q", problem)
	}
}
