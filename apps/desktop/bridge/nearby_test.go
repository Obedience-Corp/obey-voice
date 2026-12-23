//go:build !windows

package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	hosts "github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
)

func (d *other) announce(t *testing.T) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "network")
	data, err := json.Marshal([]netapi.NearbyHost{{Name: "Studio", Hint: d.creds.Fingerprint[:16], Address: d.wire.Addr().String()}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OBEY_VOICE_DEMO_NETWORK", path)
}

func (d *other) request(t *testing.T) hosts.Request {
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

func TestAComputerIsFoundAskedAndUsed(t *testing.T) {
	there := newOther(t)
	there.announce(t)
	a := newApp(t, &host{})
	a.must("nearby_watch", map[string]any{"enabled": true})
	found := a.event("nearby", func(data any) bool { return len(data.(map[string]any)["found"].([]any)) == 1 }).(map[string]any)["found"].([]any)[0].(map[string]any)
	if found["name"] != "Studio" || found["known"] != false {
		t.Fatalf("found %v", found)
	}
	ask := map[string]any{"computer_id": found["id"], "text": "Laptop"}
	refused := func(answer any, kind string) {
		t.Helper()
		why, _ := answer.(map[string]any)["refused"].(map[string]any)
		if why["kind"] != kind || why["message"] == "" {
			t.Fatalf("answered %v, want %s", answer, kind)
		}
	}
	refused(a.must("computer_ask", ask), "not_open")
	defer there.requests.Attend()()

	id := a.ask("computer_ask", ask)
	asked := a.event("asked", nil).(map[string]any)
	now := there.request(t)
	if asked["digits"] != now.Digits || asked["name"] != "Studio" || now.Name != "Laptop" {
		t.Fatalf("here %v, there %+v", asked, now)
	}
	a.must("cancel", map[string]any{"target": id})
	if _, problem := a.answer(id); problem != errCancelled.Error() {
		t.Fatalf("cancelled: %q", problem)
	}
	for deadline := time.Now().Add(5 * time.Second); there.requests.Now() != nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it is still shown there")
		}
	}

	id = a.ask("computer_ask", ask)
	if err := there.requests.Answer(t.Context(), there.request(t).ID, true); err != nil {
		t.Fatal(err)
	}
	to, problem := a.answer(id)
	if problem != "" || to.(map[string]any)["name"] != "Studio" {
		t.Fatalf("%v, %q", to, problem)
	}
	a.must("computers_watch", map[string]any{"enabled": true})
	a.event("computers", func(data any) bool {
		all := data.(map[string]any)["computers"].([]any)
		return len(all) == 1 && all[0].(map[string]any)["state"] == "ready"
	})
}

func TestADisconnectedWindowWaitsForThePersonToGoBack(t *testing.T) {
	a, there, id := paired(t)
	a.must("away_start", map[string]any{"computer_id": id, "text_only": true})
	a.event("away", func(data any) bool { return data.(map[string]any)["reconnecting"] == false })
	a.must("text", map[string]any{"text": "hello there"})
	a.state(says("You said hello there"))
	devices, err := netapi.PairedDevices(there.creds.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if cut := there.server.Disconnect(devices[0].ID); cut != 1 {
		t.Fatalf("%d windows closed", cut)
	}
	if closed := a.event("away_closed", nil).(map[string]any); closed["how"] != "disconnected" || closed["message"] == "" {
		t.Fatalf("closed as %v", closed)
	}
	time.Sleep(1500 * time.Millisecond) // it would have tried again by now
	open := there.server.Conversations()
	if len(open) != 1 || open[0].Links != 0 {
		t.Fatalf("it came back by itself, or ended: %+v", open)
	}
	a.must("computers_watch", nil)
	a.must("computers_watch", map[string]any{"enabled": true})
	a.event("computers", func(data any) bool { // it is offered to go back to
		listed := data.(map[string]any)["computers"].([]any)[0].(map[string]any)["open"].([]any)
		return len(listed) == 1 && listed[0].(map[string]any)["id"] == open[0].ID
	})
	a.must("away_start", map[string]any{"computer_id": id, "conversation": open[0].ID, "text_only": true})
	a.state(says("You said hello there"))
}

func TestTheHostScreenPassesAnAnswerOn(t *testing.T) {
	a := newApp(t, &host{control: func() (*hostctl.Host, error) {
		return hostctl.New(t.TempDir(), "obey-voice", "/nowhere/obey-voice"), nil
	}})
	a.must("host_attend", map[string]any{"enabled": true})
	a.must("host_attend", nil)
	for _, method := range []string{"host_answer", "host_disconnect"} {
		if _, problem := a.answer(a.ask(method, map[string]any{"request": "1", "device_id": "1", "enabled": true})); problem != hostctl.ErrOff.Error() {
			t.Errorf("%s while it is off: %q", method, problem)
		}
	}
	broken := newApp(t, &host{control: func() (*hostctl.Host, error) { return nil, errors.New("no program") }})
	if _, problem := broken.answer(broken.ask("host_attend", map[string]any{"enabled": true})); problem != "no program" {
		t.Fatalf("broken: %q", problem)
	}
}
