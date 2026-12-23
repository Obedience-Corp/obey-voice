//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/connect"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
)

func says(text string) func(map[string]any) bool {
	return func(state map[string]any) bool {
		turns, _ := state["turns"].([]any)
		return slices.ContainsFunc(turns, func(one any) bool { return one.(map[string]any)["content"] == text })
	}
}

func notices(prefix string) func(map[string]any) bool {
	return func(state map[string]any) bool {
		all, _ := state["notices"].([]any)
		return slices.ContainsFunc(all, func(one any) bool { return strings.HasPrefix(one.(string), prefix) })
	}
}

func TestAConversationElsewhereIsUsedLeftReturnedToAndEnded(t *testing.T) {
	a, _, id := paired(t)
	opened := a.must("away_start", map[string]any{"computer_id": id, "text_only": true}).(map[string]any)
	if opened["sound"] != false || opened["computer"].(map[string]any)["name"] != "Studio" {
		t.Fatalf("opened %v", opened)
	}
	if name := a.state(func(map[string]any) bool { return true })["name"]; name != "Mira" {
		t.Fatalf("shows %v", name)
	}
	if _, problem := a.answer(a.ask("start", nil)); problem != errOccupied.Error() {
		t.Fatalf("a second conversation: %q", problem)
	}
	a.must("text", map[string]any{"text": "hello there"})
	a.state(says("You said hello there"))
	a.must("talk_down", nil)
	a.must("talk_up", nil)
	a.must("interrupt", nil)
	a.must("persona", map[string]any{"text": "juno"})
	a.state(notices(`persona "juno"`))

	a.must("stop", nil)
	// What was left is found and gone back to, with what was said in it.
	a.must("computers_watch", map[string]any{"enabled": true})
	list := a.event("computers", func(data any) bool {
		all := data.(map[string]any)["computers"].([]any)
		return len(all) == 1 && all[0].(map[string]any)["state"] == "ready"
	}).(map[string]any)["computers"].([]any)[0].(map[string]any)
	open, saved := list["open"].([]any), list["saved"].([]any)
	if len(open) != 1 || len(saved) != 1 || saved[0].(map[string]any)["title"] != "Garden plans" {
		t.Fatalf("there is %v", list)
	}
	a.must("computers_watch", nil)
	a.must("away_start", map[string]any{"computer_id": id, "conversation": open[0].(map[string]any)["id"], "text_only": true})
	a.state(says("You said hello there"))

	a.must("away_end", nil)
	closed := a.event("away_closed", nil).(map[string]any)
	if closed["how"] != "over" || closed["saved"] != "kept" || closed["message"] != "The conversation has ended. It is saved on Studio" {
		t.Fatalf("ended as %v", closed)
	}
	// Its computer may still have it, but it is never offered again. Nor is
	// that computer asked more often than it answers.
	began := time.Now()
	for time.Since(began) < 5*time.Second {
		a.must("computers_watch", map[string]any{"enabled": true})
		a.event("computers", func(data any) bool {
			one := data.(map[string]any)["computers"].([]any)[0].(map[string]any)
			if len(one["open"].([]any)) != 0 || one["state"] == "busy" {
				t.Fatalf("lists %v", one)
			}
			return one["state"] == "ready"
		})
		time.Sleep(2 * time.Second)
	}
	a.must("computers_watch", nil)
	if _, problem := a.answer(a.ask("text", map[string]any{"text": "more"})); problem != "Start a conversation first" {
		t.Fatalf("after the end: %q", problem)
	}
}

func TestLeavingSaysItIsLeft(t *testing.T) {
	a, _, id := paired(t)
	a.must("away_start", map[string]any{"computer_id": id, "text_only": true})
	stop := a.ask("stop", nil)
	if closed := a.event("away_closed", nil).(map[string]any); closed["how"] != "left" {
		t.Fatalf("closed as %v", closed)
	}
	a.answer(stop)
}

func TestOnlyWhatConcernsTheConversationReachesIt(t *testing.T) {
	a, _, id := paired(t)
	a.must("away_start", map[string]any{"computer_id": id, "text_only": true})
	for _, method := range []string{"enroll", "enroll_remove", "preview", "worker_reload", "audio_reset",
		"audio_capture_start", "settings_refresh", "manager", "return", "quit"} {
		if _, problem := a.answer(a.ask(method, nil)); !strings.Contains(problem, "is on Studio") {
			t.Errorf("%s: %q", method, problem)
		}
	}
	for command := range awayCommands {
		if _, problem := a.answer(a.ask("text", map[string]any{"text": command})); problem == "" {
			t.Errorf("%s: %q", command, problem)
		}
	}
	// The paths of attachments are read here, and never sent.
	path := filepath.Join(t.TempDir(), "a drawing.png")
	if err := os.WriteFile(path, drawing(t, 4), 0o600); err != nil {
		t.Fatal(err)
	}
	a.must("attachment_add", map[string]any{"paths": []string{path}})
	a.must("attachment_paste", map[string]any{"text": path})
	a.must("text", map[string]any{"text": "/attach " + path})
	last := a.state(func(state map[string]any) bool { all, _ := state["notices"].([]any); return len(all) == 3 })
	for _, one := range last["notices"].([]any) {
		if text := one.(string); !strings.HasPrefix(text, "attachment_add") || !strings.Contains(text, "paths=0") || strings.Contains(text, "image=0") {
			t.Errorf("sent %q", one)
		}
	}
	if _, problem := a.answer(a.ask("attachment_add", map[string]any{"paths": []string{path + ".gone"}})); problem == "" {
		t.Error("a file that is not there was attached")
	}
}

func TestTheNetworkGoesAndComesBack(t *testing.T) {
	a, there, id := paired(t)
	a.must("away_start", map[string]any{"computer_id": id, "text_only": true})
	a.event("away", func(data any) bool { return data.(map[string]any)["reconnecting"] == false })
	a.must("text", map[string]any{"text": "before"})
	a.state(says("You said before"))

	there.wire.cut()
	a.event("away", func(data any) bool { return data.(map[string]any)["reconnecting"] == true })
	if _, problem := a.answer(a.ask("text", map[string]any{"text": "meanwhile"})); problem != "Not sent: reconnecting to Studio" {
		t.Fatalf("sent into nothing: %q", problem)
	}
	// The loop answers other things all the while.
	if a.must("ping", nil) != "pong" {
		t.Fatal("no pong")
	}
	there.wire.mend()
	a.event("away", func(data any) bool { return data.(map[string]any)["reconnecting"] == false })
	a.state(says("You said before"))
	a.must("text", map[string]any{"text": "after"})
	a.state(says("You said after"))
}

func TestEndingWhileTheNetworkIsGoneEndsItAfterwards(t *testing.T) {
	a, there, id := paired(t)
	a.must("away_start", map[string]any{"computer_id": id, "text_only": true})
	a.event("away", nil)
	there.wire.cut()
	a.event("away", func(data any) bool { return data.(map[string]any)["reconnecting"] == true })
	a.must("away_end", nil)
	there.wire.mend()
	if closed := a.event("away_closed", nil).(map[string]any); closed["how"] != "over" {
		t.Fatalf("closed as %v", closed)
	}
}

func TestNoLongerAllowedWhileConnected(t *testing.T) {
	a, there, id := paired(t)
	a.must("away_start", map[string]any{"computer_id": id, "text_only": true})
	a.event("away", nil)
	there.allow(t, false)
	there.wire.cut()
	there.wire.mend()
	closed := a.event("away_closed", nil).(map[string]any)
	if closed["how"] != "refused" || !strings.HasPrefix(closed["message"].(string), "Studio no longer allows this device") {
		t.Fatalf("closed as %v", closed)
	}
}

func TestPairingRefusalsAndCancelling(t *testing.T) {
	there, a := newOther(t), newApp(t, &host{})
	address := there.wire.Addr().String()
	for _, one := range []struct{ address, code, want string }{
		{"", "", "Enter the address the other computer shows"},
		{address, "", "Enter the code the other computer shows"},
	} {
		if _, problem := a.answer(a.ask("computer_pair", map[string]any{"address": one.address, "code": one.code})); problem != one.want {
			t.Errorf("%q %q: %q", one.address, one.code, problem)
		}
	}
	used := there.code(t)
	there.code(t) // replaces it
	if _, problem := a.answer(a.ask("computer_pair", map[string]any{"address": address, "code": used})); problem == "" {
		t.Error("an old code worked")
	}

	// One that takes the connection and says nothing.
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	waiting := a.ask("computer_pair", map[string]any{"address": silent.Addr().String(), "code": used})
	if a.must("ping", nil) != "pong" {
		t.Fatal("no pong while pairing")
	}
	a.must("cancel", map[string]any{"target": waiting})
	if _, problem := a.answer(waiting); problem != errCancelled.Error() {
		t.Fatalf("cancelled: %q", problem)
	}

	// The whole line that was copied there, in the first field.
	line := fmt.Sprintf("obey-voice connect %s --code %s", address, there.code(t))
	if to := a.must("computer_pair", map[string]any{"address": line}).(map[string]any); to["name"] != "Studio" {
		t.Fatalf("paired with %v", to)
	}
	a.must("computers_watch", map[string]any{"enabled": true})
	state := func(want string) {
		a.event("computers", func(data any) bool {
			all := data.(map[string]any)["computers"].([]any)
			return len(all) == 1 && all[0].(map[string]any)["state"] == want
		})
	}
	state("not_allowed")
	there.allow(t, true)
	state("ready")
	there.wire.hush()
	state("looking") // before it is known that it has gone
}

type soundFake struct {
	running, closed atomic.Bool
	ends            chan error
	retaken         atomic.Int32
}

func (s *soundFake) Run(ctx context.Context, _ *agentlink.Conn) error {
	s.running.Store(true)
	defer s.running.Store(false)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-s.ends:
		return err
	}
}
func (s *soundFake) Close() error { s.closed.Store(true); return nil }
func (s *soundFake) Retake()      { s.retaken.Add(1) }

// near is a conversation reached over a socket, with no network between.
func near(t *testing.T, sound *soundFake) (*away, *talk, *eventWriter, func() awayClosed) {
	t.Helper()
	fakeInstall(t)
	socket := filepath.Join(shortDir(t), "c.sock")
	c := &talk{over: make(chan struct{})}
	server, err := agentlink.ListenAt(t.Context(), socket, "Obey Voice", c, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	c.server = server
	dial := func(ctx context.Context) (*agentlink.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
		if err != nil {
			return nil, err
		}
		return agentlink.Open(ctx, conn)
	}
	out := &eventWriter{messages: make(chan map[string]any, 4096)}
	a := newAway(connect.Computer{Name: "Studio"}, dial, sound, &output{enc: json.NewEncoder(out)})
	first, err := dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	closed := make(chan awayClosed, 1)
	go func() { closed <- a.run(ctx, first) }()
	return a, c, out, func() awayClosed { cancel(); return <-closed }
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ov")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(dir) })
	return dir
}

func soon(t *testing.T, what string, so func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); !so(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

func TestSoundIsLetGoAndTakenBackOnlyWhenAsked(t *testing.T) {
	sound := &soundFake{ends: make(chan error)}
	a, _, out, leave := near(t, sound)
	soon(t, "sound", sound.running.Load)
	sound.ends <- fmt.Errorf("another: %w", agentlink.ErrSeatTaken)
	out.until(t, func(v map[string]any) bool {
		return v["event"] == "away_sound" && v["data"] == "Another window has the microphone and speaker of this conversation"
	})
	if sound.running.Load() || sound.retaken.Load() != 0 {
		t.Fatal("it took the sound back by itself")
	}
	soon(t, "waiting to be asked", func() bool { a.retake(); return sound.retaken.Load() == 1 })
	soon(t, "sound again", sound.running.Load)
	if closed := leave(); closed.How != "left" || sound.running.Load() || !sound.closed.Load() {
		t.Fatalf("%+v, running %v, closed %v", closed, sound.running.Load(), sound.closed.Load())
	}
}

func TestPicturesAreBroughtHereAndForgotten(t *testing.T) {
	a, _, out, leave := near(t, &soundFake{ends: make(chan error)})
	// The same process is both computers, so its store is the other one's.
	good := stored(t, drawing(t, 8))
	gone := chatmedia.Ref{ID: strings.Repeat("a", 64), Name: "gone", Format: "png"}
	there := func(r chatmedia.Ref) string {
		return fmt.Sprintf(`{"id":%q,"name":"drawing","format":"png","path":%q}`, r.ID, chatmedia.DefaultStore().Path(r))
	}
	// Told once: they show by themselves when they have come.
	a.show([]byte(`{"turns":[{"role":"assistant","content":"Here","attachments":[`+there(good)+","+there(gone)+`]}]}`), false)
	var shown []any
	out.until(t, func(v map[string]any) bool {
		if v["event"] != "state" {
			return false
		}
		turns, _ := v["data"].(map[string]any)["turns"].([]any)
		if len(turns) == 0 {
			return false
		}
		shown = turns[0].(map[string]any)["attachments"].([]any)
		return shown[0].(map[string]any)["path"] != "" && shown[1].(map[string]any)["problem"] != ""
	})
	path := shown[0].(map[string]any)["path"].(string)
	if path == chatmedia.DefaultStore().Path(good) || shown[1].(map[string]any)["path"] != "" {
		t.Fatalf("shows %v", shown)
	}
	if data, err := os.ReadFile(path); err != nil || len(data) == 0 {
		t.Fatalf("%d bytes, %v", len(data), err)
	}
	leave()
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the pictures are still here: %v", err)
	}
}

func TestAMessageThatNeverArrivedIsGivenBack(t *testing.T) {
	out := &eventWriter{messages: make(chan map[string]any, 64)}
	a := newAway(connect.Computer{Name: "Studio"}, nil, nil, &output{enc: json.NewEncoder(out)})
	a.requests = make(chan agentlink.Request, 8)
	state := func(turns string) []byte { return []byte(`{"turns":[` + turns + `]}`) }
	once := `{"role":"user","content":"yes"}`
	a.show(state(once), true)
	if err := a.act(request{Method: "text", Text: "yes"}); err != nil {
		t.Fatal(err)
	}
	a.show(state(once), false)
	a.show(state(once), true) // connected again, and it is not there
	if v := out.until(t, func(v map[string]any) bool { return v["event"] == "away_unsent" }); v["data"] != "yes" {
		t.Fatalf("gave back %v", v)
	}
	if err := a.act(request{Method: "text", Text: "yes"}); err != nil {
		t.Fatal(err)
	}
	a.show(state(once+","+once), true)
	if a.unsent != nil {
		t.Fatal("it arrived, and still counts as unsent")
	}
	for len(out.messages) > 0 {
		if v := <-out.messages; v["event"] == "away_unsent" {
			t.Fatal("a message that arrived was given back")
		}
	}
}
