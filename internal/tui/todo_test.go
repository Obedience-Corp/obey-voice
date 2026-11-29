package tui

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/events"
)

func todoEvent() events.TodoChanged {
	return events.TodoChanged{Persona: "first", Name: "First", Items: []events.TodoItem{
		{Text: "read the notes", Status: "completed"},
		{Text: "write the summary", Status: "in_progress"},
		{Text: "reply", Status: "pending"},
	}}
}

func TestBridgeShowsTodoChangedAsAChecklist(t *testing.T) {
	bus := events.NewBus()
	bridge := newEventBridge(4)
	bridge.attach(bus)
	want := todoEvent()
	bus.Emit(want)
	msg := (<-bridge.ch).(busEventMsg)
	if !reflect.DeepEqual(msg.event, want) || !isDurableBridgeMsg(msg) {
		t.Fatalf("todo event=%#v durable=%t", msg.event, isDurableBridgeMsg(msg))
	}
	m := sizedConversation(t, 80, 24)
	m.handleEvent(want)
	last := m.items[len(m.items)-1]
	if last.kind != chatItemSys || last.hang != "todo · First\n✓ read the notes\n▸ write the summary\n○ reply" {
		t.Fatalf("last chat item = %q", last.hang)
	}
	activity := m.activity[len(m.activity)-1]
	if activity.stage != "todo" || activity.detail != "First · 1 of 3 done · now: write the summary" {
		t.Fatalf("activity = %+v", activity)
	}
}

func TestTodoChecklistWhenEmpty(t *testing.T) {
	if got := todoChecklist(events.TodoChanged{Persona: "first"}); !strings.HasSuffix(got, "first · empty") {
		t.Fatalf("checklist = %q", got)
	}
}
