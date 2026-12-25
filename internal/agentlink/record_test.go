package agentlink

import (
	"encoding/json"
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/tui"
)

// Only a device that says it records is asked to, and only while it is there.
func TestADeviceIsAskedToRecordAndSaysWhatBecameOfIt(t *testing.T) {
	server, chat := serving(t)
	if server.CanRecord() || server.Record("standup") {
		t.Fatal("nobody is there to record")
	}
	watcher := dial(t)
	_ = watcher.Send(Request{Method: MethodWatch, Protocol: Protocol})
	until(t, "one watching", func() bool { n, ok := last[tui.WatchMsg](chat); return ok && n == 1 })
	if server.CanRecord() {
		t.Fatal("a watcher that did not say so was taken for one that records")
	}

	device := dial(t)
	_ = device.Send(Request{Method: MethodWatch, Protocol: Protocol, Records: true})
	until(t, "a device that records", server.CanRecord)
	if !server.Record("standup") {
		t.Fatal("the device was not asked")
	}
	var asked Record
	if err := json.Unmarshal(next(t, device, EventRecord).Data, &asked); err != nil || asked.Title != "standup" {
		t.Fatalf("asked = %+v, %v", asked, err)
	}
	want := tui.Recorded{Title: "standup", Seconds: 1920, Meeting: "standup-20261225.meeting"}
	_ = device.Send(Request{Method: MethodRecorded, Recorded: &want})
	until(t, "the chat told of the recording", func() bool { got, ok := last[tui.Recorded](chat); return ok && got == want })

	_ = device.Close()
	until(t, "the device gone", func() bool { return !server.CanRecord() })
}
