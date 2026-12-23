package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/Obedience-Corp/obey-voice/internal/connect"
	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

type fakeHost struct {
	calls   []string
	updates chan hostctl.Update
	onErr   error

	attended atomic.Int32
}

func (f *fakeHost) did(what string, args ...any) error {
	f.calls = append(f.calls, fmt.Sprintf(what, args...))
	return nil
}
func (f *fakeHost) Watch(context.Context) <-chan hostctl.Update { return f.updates }
func (f *fakeHost) TurnOn(context.Context) error                { _ = f.did("on"); return f.onErr }
func (f *fakeHost) TurnOff(context.Context) (int, error)        { return 2, f.did("off") }
func (f *fakeHost) SetAtLogin(_ context.Context, on bool) error { return f.did("login %v", on) }
func (f *fakeHost) OnPort(port int) error                       { f.onErr = nil; return f.did("port %d", port) }
func (f *fakeHost) Allow(id string) error                       { return f.did("allow %s", id) }
func (f *fakeHost) Disallow(id string) error                    { return f.did("disallow %s", id) }
func (f *fakeHost) Remove(id string) error                      { return f.did("remove %s", id) }
func (f *fakeHost) Code(_ context.Context, fresh bool) (hostctl.Code, error) {
	return hostctl.Code{}, f.did("code %v", fresh)
}

func (f *fakeHost) Attend(ctx context.Context) {
	f.attended.Add(1)
	<-ctx.Done()
	f.attended.Add(-1)
}
func (f *fakeHost) Answer(_ context.Context, id string, allow bool) error {
	return f.did("answer %s %v", id, allow)
}
func (f *fakeHost) Disconnect(_ context.Context, id string) (int, error) {
	return 1, f.did("disconnect %s", id)
}

func (f *fakeHost) want(t *testing.T, calls ...string) {
	t.Helper()
	if !slices.Equal(f.calls, calls) {
		t.Fatalf("called %q, want %q", f.calls, calls)
	}
	f.calls = nil
}

func hostScreen(t *testing.T) (hostModel, *fakeHost) {
	t.Helper()
	f := &fakeHost{updates: make(chan hostctl.Update)}
	m := newHostScreen(t.Context(), f)
	t.Cleanup(m.close)
	return m, f
}

// told is the screen after the host's state has changed, with whatever that
// has it do done.
func told(m hostModel, s hostctl.Status) hostModel {
	m, cmd := m.onStatus(hostctl.Update{Status: s})
	if m.asking && cmd != nil {
		for _, c := range cmd().(tea.BatchMsg)[1:] {
			m, _ = m.Update(c())
		}
	}
	return m
}

func hostKeys(m hostModel, keys ...tea.KeyType) hostModel {
	for _, key := range keys {
		var cmd tea.Cmd
		if m, cmd = m.Update(tea.KeyMsg{Type: key}); cmd != nil {
			m, _ = m.Update(cmd())
		}
	}
	return m
}

func on(devices ...hostctl.Device) hostctl.Status {
	return hostctl.Status{Supported: true, On: true, LoginSupported: true, Background: true, Name: "desk", Address: "192.0.2.7", Devices: devices}
}

func wantText(t *testing.T, view string, texts ...string) {
	t.Helper()
	plain := strings.Join(strings.Fields(ansi.Strip(view)), " ")
	for _, text := range texts {
		if !strings.Contains(plain, text) {
			t.Errorf("no %q in:\n%s", text, ansi.Strip(view))
		}
	}
}

func TestHostScreenTurnsOnAndShowsACode(t *testing.T) {
	m, f := hostScreen(t)
	m = told(m, hostctl.Status{Supported: true, LoginSupported: true})
	m = hostKeys(m, tea.KeyEnter)
	f.want(t, "on")
	m = told(m, on())
	f.want(t, "code false")
	s := on()
	s.Code = &hostctl.Code{Code: "482913-ABCD-EFGH-JKMN-PQRS", Address: "192.0.2.7", Expires: time.Now().Add(time.Minute), Command: "obey-voice connect 192.0.2.7 --code 482913-ABCD-EFGH-JKMN-PQRS"}
	m = told(m, s)
	wantText(t, m.View(), "Address 192.0.2.7", "Code 482913-ABCD-EFGH-JKMN-PQRS", "Works once, until")

	clip := &testClipboard{}
	m.clipboard, m.at = clip, hostRowCopy
	m = hostKeys(m, tea.KeyEnter)
	if clip.value != s.Code.Command {
		t.Errorf("copied %q", clip.value)
	}
	expired := *s.Code
	expired.Expires = time.Now().Add(-time.Second)
	s.Code = &expired
	m = told(m, s)
	wantText(t, m.View(), "The code has expired", "New code")
	if strings.Contains(m.View(), expired.Code) {
		t.Error("an expired code is still shown")
	}
	m.at = hostRowLogin
	hostKeys(m, tea.KeyEnter)
	f.want(t, "login true")
}

func TestHostScreenAllowsOnlyWhenAsked(t *testing.T) {
	m, f := hostScreen(t)
	tablet := hostctl.Device{ID: "1", Name: "tablet", Allowed: true}
	m = told(m, on(tablet))
	m.at = hostDevice + "1"
	m = hostKeys(m, tea.KeyEnter, tea.KeyDown, tea.KeyDown)
	if m.at != hostDeviceDrop+"1" {
		t.Fatalf("at %q", m.at)
	}
	// A device turning up leaves the cursor where it was.
	laptop := hostctl.Device{ID: "2", Name: "laptop"}
	m = told(m, on(laptop, tablet))
	if m.at != hostDeviceDrop+"1" {
		t.Fatalf("a new device moved the cursor to %q", m.at)
	}
	f.want(t)
	m.at = hostDevice + "2"
	m = hostKeys(m, tea.KeyDown)
	wantText(t, m.View(), "asks to be allowed", "anything you can do at this computer", "run commands")
	m = hostKeys(m, tea.KeyEnter)
	f.want(t, "allow 2")
	// What the cursor was on is gone: Enter now only leaves.
	m.at = hostDeviceDrop + "1"
	m = told(m, on())
	if m.at != setupRowBack {
		t.Fatalf("at %q", m.at)
	}
}

func TestHostScreenAsksBeforeEndingConversations(t *testing.T) {
	m, f := hostScreen(t)
	s := on(hostctl.Device{ID: "1", Name: "tablet", Allowed: true, Connected: true, Conversations: 2})
	s.Conversations = 2
	m = told(m, s)
	m = hostKeys(m, tea.KeyEnter)
	f.want(t)
	wantText(t, m.View(), "Turn off, and end 2 conversations", "connected now")
	m = hostKeys(m, tea.KeyEnter) // Keep it on
	f.want(t)
	m = hostKeys(m, tea.KeyEnter, tea.KeyDown, tea.KeyEnter)
	f.want(t, "off")
	wantText(t, m.View(), "2 conversations ended and saved")
}

func TestHostScreenOffersAnotherPort(t *testing.T) {
	m, f := hostScreen(t)
	f.onErr = &hostctl.PortError{Port: 7263, Free: 7264}
	m = told(m, hostctl.Status{Supported: true})
	m = hostKeys(m, tea.KeyEnter)
	wantText(t, m.View(), "is using port 7263", "Use port 7264 instead")
	hostKeys(m, tea.KeyDown, tea.KeyEnter)
	f.want(t, "on", "port 7264", "on")
}

func TestHostScreenNamesKeysOnlyTheShellHas(t *testing.T) {
	m, _ := hostScreen(t)
	s := on()
	s.ShellKeys = []string{"EXAMPLE_API_KEY"}
	wantText(t, told(m, s).View(), "do not have EXAMPLE_API_KEY, set only in your shell")
}

func TestHostScreenShowsAProblemWhileItIsOn(t *testing.T) {
	m, _ := hostScreen(t)
	s := on()
	s.Problem = "It is waiting."
	wantText(t, told(m, s).View(), "It is waiting.", "They see it as")
}

// The screens fit, with many devices that have long names, and whatever is
// chosen is on the screen.
func TestDeviceScreensFit(t *testing.T) {
	m, _ := hostScreen(t)
	c, _ := connectScreen(t)
	var devices []hostctl.Device
	for i := range 14 {
		name := fmt.Sprintf("The old laptop in the living room, number %d", i)
		devices = append(devices, hostctl.Device{ID: fmt.Sprint(i), Name: name, Allowed: i > 1, Connected: i == 3})
		id := fmt.Sprint(i)
		c.known = append(c.known, connect.Computer{ID: id, Name: name, Address: "192.0.2.7"})
		c.looks[id] = computerLook{done: true}
	}
	s := on(devices...)
	s.Code = &hostctl.Code{Code: "482913-ABCD-EFGH-JKMN-PQRS", Address: "192.0.2.7", Expires: time.Now().Add(time.Minute)}
	m = told(m, s)
	c.listed, c.open = true, "3"
	look := computerLook{done: true}
	for i := range 40 {
		look.there.Saved = append(look.there.Saved, host.Saved{ID: fmt.Sprint(i), Title: strings.Repeat("plans for the garden ", 4), Turns: 3, Updated: time.Now()})
	}
	c.looks["3"], c.allSaved = look, true
	for _, size := range [][2]int{{120, 40}, {80, 24}, {60, 20}, {40, 16}, {30, 10}} {
		check := func(view func() string, rows []setupRow, at *string) {
			for _, row := range rows {
				if row.key == "" {
					continue
				}
				*at = row.key
				text := ansi.Strip(view())
				lines := strings.Split(text, "\n")
				if len(lines) > size[1] {
					t.Fatalf("%v at %q: %d lines", size, row.key, len(lines))
				}
				for _, line := range lines {
					if ansi.StringWidth(line) > size[0] {
						t.Fatalf("%v at %q: too wide: %q", size, row.key, line)
					}
				}
				if !strings.Contains(text, "▸") {
					t.Fatalf("%v at %q: it is off the screen:\n%s", size, row.key, text)
				}
			}
		}
		m.width, m.height = size[0], size[1]
		check(func() string { return m.View() }, m.rows(), &m.at)
		c, _ = c.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		check(func() string { return c.View() }, c.rows(), &c.at)
	}
}

func TestADeviceNameCannotDraw(t *testing.T) {
	if got := plainName("a\x1b[2Jb\nAllowed\u202e c"); got != "ab Allowed c" {
		t.Errorf("%q", got)
	}
}

type fakeComputers struct {
	known []connect.Computer
	there connect.There
	err   error
	calls []string
	asked *connect.Asked
}

func (f *fakeComputers) Nearby(context.Context) <-chan connect.Search { return nil }
func (f *fakeComputers) Ask(_ context.Context, id, device string) (*connect.Asked, error) {
	f.did("ask %s %s", id, device)
	return f.asked, f.err
}
func (f *fakeComputers) did(what string, args ...any) {
	f.calls = append(f.calls, fmt.Sprintf(what, args...))
}
func (f *fakeComputers) List() ([]connect.Computer, error) { return f.known, nil }
func (f *fakeComputers) DeviceName() string                { return "laptop" }
func (f *fakeComputers) Forget(id string) error            { f.did("forget %s", id); return nil }
func (f *fakeComputers) Look(context.Context, string) (connect.There, error) {
	return f.there, f.err
}
func (f *fakeComputers) Pair(_ context.Context, address, code, device string) (connect.Computer, error) {
	f.did("pair %s %s %s", address, code, device)
	return connect.Computer{ID: "1", Name: "desk", Address: address}, nil
}
func (f *fakeComputers) Start(_ context.Context, id string, want host.StartRequest) (*connect.Conversation, error) {
	f.did("start %s %+v", id, want)
	return &connect.Conversation{ID: "c", Computer: connect.Computer{ID: id, Name: "desk"}}, f.err
}
func (f *fakeComputers) Return(_ context.Context, id, conversation string) (*connect.Conversation, error) {
	f.did("return %s %s", id, conversation)
	return &connect.Conversation{ID: conversation, Computer: connect.Computer{ID: id, Name: "desk"}}, f.err
}

func connectScreen(t *testing.T) (connectModel, *fakeComputers) {
	t.Helper()
	f := &fakeComputers{}
	m := newConnectScreen(t.Context(), f, &config.Config{}, func(string, any) error { return nil })
	t.Cleanup(m.close)
	return m, f
}

func TestConnectScreenPairsWaitsAndOpens(t *testing.T) {
	m, f := connectScreen(t)
	m, _ = m.Update(computersMsg{ctx: m.ctx})
	paste := "obey-voice connect 192.0.2.7 --code 482913-ABCD-EFGH-JKMN-PQRS"
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(paste), Paste: true})
	if m.at != connectRowPair {
		t.Fatalf("after pasting the command, at %q", m.at)
	}
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	wantText(t, m.View(), "Pairing…", "Stop")
	m, _ = m.Update(cmd())
	if want := "pair 192.0.2.7 482913-ABCD-EFGH-JKMN-PQRS laptop"; !slices.Equal(f.calls, []string{want}) {
		t.Fatalf("%q", f.calls)
	}
	looked := func(there connect.There, err error) {
		m, _ = m.Update(computerLookedMsg{m.ctx, "1", m.turn["1"], computerLook{true, there, err}})
	}
	looked(connect.There{}, &connect.Error{Kind: connect.NotAllowed, Message: "not yet"})
	wantText(t, m.View(), "Waiting for desk to allow this device")

	there := connect.There{Computer: connect.Computer{ID: "1", Name: "desk"},
		Open: []host.Conversation{{ID: "left"}}, Saved: []host.Saved{{ID: "s", Title: "Garden plans"}}}
	looked(there, nil)
	wantText(t, m.View(), "desk allows this device", "New conversation", "Go back to the one left open", "Garden plans")
	if m.at != connectNew+"1" {
		t.Fatalf("at %q", m.at)
	}
	f.calls = nil
	for _, at := range []string{connectNew + "1", connectBack + "left", connectSaved + "s"} {
		m.at = at
		var cmd tea.Cmd
		if m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil {
			t.Fatalf("nothing opened at %q", at)
		}
		if opened, ok := cmd().(computerOpenedMsg); !ok || opened.err != nil {
			t.Fatalf("%+v", opened)
		}
		m.done()
	}
	if want := []string{
		fmt.Sprintf("start 1 %+v", host.StartRequest{}), "return 1 left", fmt.Sprintf("start 1 %+v", host.StartRequest{Resume: "s"}),
	}; !slices.Equal(f.calls, want) {
		t.Errorf("%q, want %q", f.calls, want)
	}
}

func devicesApp(t *testing.T) App {
	t.Helper()
	app := newApp(&config.Config{}, nil, nil).withDevices(&Devices{Host: &fakeHost{updates: make(chan hostctl.Update)}, Computers: &fakeComputers{}})
	app.runCtx = t.Context()
	app.width, app.height = 80, 24
	return app
}

func TestLauncherOpensBothScreensAndFits(t *testing.T) {
	app := devicesApp(t)
	for action, want := range map[launcherAction]screen{actionRemote: screenHost, actionConnect: screenConnect} {
		m := app.launcher
		m.cursor = slices.IndexFunc(m.items, func(i launcherItem) bool { return i.action == action })
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if got := cmd().(switchScreenMsg); screen(got) != want {
			t.Errorf("%v opens %v", action, got)
		}
	}
	m := app.launcher.withBanner("Conversation saved on desk", false)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if n := strings.Count(m.View(), "\n"); n > 24 {
		t.Errorf("the menu takes %d lines of 24", n)
	}
	if plain := newApp(&config.Config{}, nil, nil).launcher; slices.ContainsFunc(plain.items, func(i launcherItem) bool { return i.action == actionConnect }) {
		t.Error("offered where there is no way to do it")
	}
}

func TestAClosedWindowReturnsToTheMenuOrSaysWhy(t *testing.T) {
	desk := connect.Computer{ID: "1", Name: "desk"}
	for name, c := range map[string]struct {
		msg    windowClosedMsg
		screen screen
		says   string
	}{
		"left":    {windowClosedMsg{end: WindowEnd{Left: true}}, screenLauncher, "Still open on desk"},
		"saved":   {windowClosedMsg{end: WindowEnd{Saved: true}}, screenLauncher, "Conversation saved on desk"},
		"removed": {windowClosedMsg{err: &connect.Error{Message: "desk has removed this device"}}, screenConnect, "desk has removed this device"},
		"ended":   {windowClosedMsg{end: WindowEnd{Why: "The host was turned off", Saved: true}}, screenConnect, "What was said is saved on desk"},
	} {
		t.Run(name, func(t *testing.T) {
			c.msg.computer = desk
			model, _ := devicesApp(t).Update(c.msg)
			app := model.(App)
			if app.screen != c.screen {
				t.Fatalf("on screen %v", app.screen)
			}
			wantText(t, app.View(), c.says)
		})
	}
	model, _ := devicesApp(t).Update(windowClosedMsg{computer: desk, stopped: true})
	if !model.(App).quitting {
		t.Error("the terminal closed, and the app goes on")
	}
}
