package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func startElsewhere(t *testing.T, fail error) (*agentRun, *[]Copied) {
	t.Helper()
	config.SetConfigDirForTest(t, t.TempDir())
	r := &agentRun{t: t, done: make(chan error, 1), fail: fail}
	var copied []Copied
	r.agent = &Agent{
		State:     func(s DesktopState) { r.mu.Lock(); r.state = s; r.mu.Unlock() },
		Frame:     func(view string) { r.mu.Lock(); r.frames++; r.lastView = view; r.mu.Unlock() },
		Left:      func() { r.mu.Lock(); r.left++; r.mu.Unlock() },
		Elsewhere: &Elsewhere{Copy: func(c Copied) { r.mu.Lock(); copied = append(copied, c); r.mu.Unlock() }, Bell: func() {}, TypingOnly: true},
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.stop = cancel
	go func() { r.done <- r.agent.Run(ctx, &config.Config{}, r.build) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-r.done:
		case <-time.After(5 * time.Second):
		}
	})
	r.agent.Send(WatchMsg(1))
	r.agent.Send(AttachMsg{Width: 80, Height: 24})
	return r, &copied
}

// Quitting ends and saves the conversation, as it does in the terminal app.
// Losing the window does not.
func TestQuittingElsewhereEndsTheConversation(t *testing.T) {
	r, _ := startElsewhere(t, nil)
	r.until("a conversation on the screen", func() bool { return r.state.SessionID == "new-1" && !r.state.Busy && r.frames > 0 })
	r.until("the screen says it is typing only", func() bool { return strings.Contains(r.lastView, "typing only") })
	r.mu.Lock()
	for _, wrong := range []string{"mic off", "audio n/a", "speakers", "^G", "^O"} {
		if strings.Contains(r.lastView, wrong) {
			t.Errorf("a typed conversation shows %q:\n%s", wrong, r.lastView)
		}
	}
	r.mu.Unlock()
	r.agent.Send(DetachMsg())
	r.agent.Send(WatchMsg(0))
	time.Sleep(50 * time.Millisecond)
	r.mu.Lock()
	if len(r.saved) > 0 || len(r.cleaned) > 0 {
		t.Error("a lost window ended the conversation")
	}
	r.mu.Unlock()
	if working := r.agent.Working(t.Context()); working {
		t.Error("an idle conversation is working")
	}

	r.agent.Send(WatchMsg(1))
	r.agent.Send(AttachMsg{Width: 80, Height: 24})
	r.agent.Send(tea.KeyMsg{Type: tea.KeyCtrlC})
	select {
	case err := <-r.done:
		r.done <- err
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("quitting did not end the agent")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.saved) != 1 || len(r.cleaned) != 1 || r.left != 0 {
		t.Errorf("saved %q, cleaned %q, left %d", r.saved, r.cleaned, r.left)
	}
	if !strings.Contains(r.lastView, "Saving the conversation") {
		t.Errorf("the last screen was %q", r.lastView)
	}
	if r.agent.Session() != "new-1" || r.agent.Working(t.Context()) {
		t.Errorf("session %q, or still working", r.agent.Session())
	}
}

// A conversation open on another device sends the person to the menu, with
// the device's name. It is not a failure that ends the agent.
func TestAConversationOpenElsewhereGoesToTheMenu(t *testing.T) {
	r, _ := startElsewhere(t, &SessionOpenError{Where: "tablet"})
	r.until("the menu says where it is", func() bool { return strings.Contains(r.lastView, "open on tablet") })
}

func TestTheClipboardIsTheWindows(t *testing.T) {
	var copied []Copied
	e := &Elsewhere{Copy: func(c Copied) { copied = append(copied, c) }, Bell: func() {}}
	clip := elsewhereClipboard{e}
	picture := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(picture, []byte("pixels"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(clip.WriteAll("words"), clip.WriteImage(t.Context(), picture, "png")); err != nil {
		t.Fatal(err)
	}
	if len(copied) != 2 || copied[0].Text != "words" || string(copied[1].Image) != "pixels" || copied[1].Format != "png" {
		t.Errorf("copied %+v", copied)
	}
	if text, err := clip.ReadAll(); err == nil {
		t.Errorf("read %q from the clipboard of the computer the chat runs on", text)
	}
}

func TestLocalPictures(t *testing.T) {
	picture := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(picture, []byte("pixels"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := LocalPictures(picture); err != nil || len(got) != 1 || string(got[0]) != "pixels" {
		t.Errorf("a picture here: %q, %v", got, err)
	}
	for _, text := range []string{"hello there", picture + ".gone.png", "look at " + picture + " please"} {
		if got, err := LocalPictures(text); err != nil || got != nil {
			t.Errorf("%q: %q, %v", text, got, err)
		}
	}
}

func TestASpokenConversationShowsWhetherADeviceHasItsSound(t *testing.T) {
	silent := true
	m := sizedConversation(t, 80, 24)
	m.ready, m.width, m.height, m.outputAvailable = true, 120, 40, true
	m.soundAway = func() bool { return silent }
	if view := m.View(); !strings.Contains(view, "no microphone or speaker connected") || strings.Contains(view, "audio on") {
		t.Errorf("with no device:\n%s", view)
	}
	silent = false
	if view := m.View(); strings.Contains(view, "connected") || !strings.Contains(view, "audio on") {
		t.Errorf("with one:\n%s", view)
	}
}
