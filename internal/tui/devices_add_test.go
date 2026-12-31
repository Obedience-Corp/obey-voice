package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/Obedience-Corp/obey-voice/internal/connect"
	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
)

func nearby(devices ...hostctl.Device) hostctl.Status {
	s := on(devices...)
	s.Nearby = true
	return s
}

func asks(name string) hostctl.Status {
	s := nearby()
	s.Request = &host.Request{ID: "r1", Name: name, Digits: "482913", Expires: time.Now().Add(time.Minute)}
	return s
}

func TestHostScreenSaysWhatToDoBeforeAnyCode(t *testing.T) {
	m, f := hostScreen(t)
	m = told(m, nearby())
	f.want(t)
	wantText(t, m.View(), "choose Connect to another computer", "It runs in the background. Closing this app does not stop it.", "Use a code to scan or type instead")
	if strings.Contains(m.View(), "Copy address") {
		t.Error("a code is shown")
	}
	m.at = hostRowByCode
	hostKeys(m, tea.KeyEnter)
	f.want(t, "code false")
}

func TestHostScreenSaysWhyDevicesDoNotFindIt(t *testing.T) {
	m, f := hostScreen(t)
	m = told(m, nearby())
	s := on()
	s.NearbyProblem = hostctl.UnheardNote("darwin")
	m = told(m, s)
	wantText(t, m.View(), "Devices cannot find this computer yet", "Local Network", "Show a code to scan or type")
	if strings.Contains(m.View(), "by itself") {
		t.Error("it still says that devices find it")
	}
	f.want(t)
}

func TestARequestComesFirstAndIsAnsweredOnce(t *testing.T) {
	m, f := hostScreen(t)
	m.width, m.height = 80, 24
	m = told(m, nearby())
	m = told(m, asks("Pocket\x1b[2J"))
	view := ansi.Strip(m.View())
	wantText(t, view, "Pocket wants to use this computer. Does it show 482 913?", "█ █ █▀█ ▀▀█ █▀█ ▀█ ▀▀█", "run commands", "Allow", "Don't allow")
	if strings.Index(view, "Pocket wants") > strings.Index(view, "Let my other") && strings.Contains(view, "Let my other") {
		t.Error("it is not first")
	}
	// A press meant for what was there before allows nothing.
	m = hostKeys(m, tea.KeyEnter)
	f.want(t)
	m.asked = time.Now().Add(-2 * answerAfter)
	m = hostKeys(m, tea.KeyEnter)
	f.want(t, "answer r1 true")
	wantText(t, m.View(), "Pocket is allowed")

	m = told(m, nearby(hostctl.Device{ID: "1", Name: "Pocket", Allowed: true}))
	if strings.Contains(m.View(), "no longer asks") {
		t.Error("said of one that was allowed")
	}
	next := asks("Tablet")
	next.Request.ID = "r2"
	m = told(m, next)
	m.asked = time.Now().Add(-2 * answerAfter)
	m = hostKeys(m, tea.KeyDown, tea.KeyEnter)
	f.want(t, "answer r2 false")
}

func TestARequestThatWentIsNotAnswered(t *testing.T) {
	m, f := hostScreen(t)
	m = told(m, asks("Pocket"))
	m.asked = time.Now().Add(-2 * answerAfter)
	m = told(m, nearby())
	wantText(t, m.View(), "Pocket no longer asks")
	if m.at != setupRowBack {
		t.Errorf("at %q", m.at)
	}
	m.at = hostRowAllow
	hostKeys(m, tea.KeyEnter)
	f.want(t)
}

func TestTheHostTakesRequestsWhileItsScreenIsOpen(t *testing.T) {
	m, f := hostScreen(t)
	is := func(n int32) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); f.attended.Load() != n; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%d screens, want %d", f.attended.Load(), n)
			}
		}
	}
	is(1)
	m.close()
	is(0)
}

func TestHostScreenDisconnects(t *testing.T) {
	m, f := hostScreen(t)
	m.width, m.height = 80, 50
	m = told(m, nearby(hostctl.Device{ID: "1", Name: "tablet", Allowed: true, Connected: true}, hostctl.Device{ID: "2", Name: "laptop", Allowed: true}))
	m.at = hostDevice + "1"
	m = hostKeys(m, tea.KeyEnter, tea.KeyDown)
	wantText(t, m.View(), "Disconnect", "do not come back by themselves", "It stays allowed", "Stop allowing it", "Remove")
	m = hostKeys(m, tea.KeyEnter)
	f.want(t, "disconnect 1")
	wantText(t, m.View(), "tablet is disconnected. It is still allowed")
	m.open["2"] = true
	if slices.ContainsFunc(m.rows(), func(r setupRow) bool { return r.key == hostDeviceCut+"2" }) {
		t.Error("offered for one that is not connected")
	}
}

func searchedFor(m connectModel, done bool, found ...connect.Nearby) connectModel {
	m, _ = m.Update(nearbyMsg{m.nearby, connect.Search{Found: found, Done: done}, true})
	return m
}

func TestConnectScreenFindsAsksAndGoesOn(t *testing.T) {
	m, f := connectScreen(t)
	m, _ = m.Update(computersMsg{ctx: m.ctx})
	wantText(t, m.View(), "Looking for computers…", "Not listed? Use an address and code")
	m = searchedFor(m, true)
	wantText(t, m.View(), "No other computer found yet", "Use on another device")
	m = searchedFor(m, true, connect.Nearby{ID: "a", Name: "desk"}, connect.Nearby{ID: "b", Name: "tower"})
	if m.at != connectNear+"a" {
		t.Fatalf("at %q", m.at)
	}
	answer := make(chan error, 1)
	f.asked = &connect.Asked{Name: "desk", Digits: "482913", Wait: func(context.Context) (connect.Computer, error) {
		return connect.Computer{ID: "a", Name: "desk"}, <-answer
	}}
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m, cmd = m.Update(cmd())
	if !slices.Equal(f.calls, []string{"ask a laptop"}) {
		t.Fatalf("%q", f.calls)
	}
	wantText(t, m.View(), "Does desk show 482 913?", "choose Allow there", "Stop asking")
	answer <- nil
	m, _ = m.Update(cmd())
	m, _ = m.Update(computerLookedMsg{m.ctx, "a", m.turn["a"], computerLook{done: true, there: connect.There{Computer: connect.Computer{ID: "a", Name: "desk"}}}})
	wantText(t, m.View(), "desk allows this device", "New conversation", "tower")
	if m.at != connectNew+"a" {
		t.Errorf("at %q", m.at)
	}
}

func TestConnectScreenSaysWhyItWasNotLetIn(t *testing.T) {
	for kind, form := range map[connect.Kind]bool{connect.NotOpen: false, connect.Waiting: false, connect.Declined: false, connect.Expired: false, connect.Older: true} {
		m, f := connectScreen(t)
		m, _ = m.Update(computersMsg{ctx: m.ctx})
		m = searchedFor(m, true, connect.Nearby{ID: "a", Name: "desk"})
		f.err = &connect.Error{Kind: kind, Message: "this is why"}
		m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		m, _ = m.Update(cmd())
		wantText(t, m.View(), "this is why", "desk")
		if m.busy != "" || m.asked != nil || m.byCode != form {
			t.Errorf("%s: busy %q, the address and code shown: %v", kind, m.busy, m.byCode)
		}
	}
}

func TestStoppingAskingEndsTheRequest(t *testing.T) {
	m, f := connectScreen(t)
	m, _ = m.Update(computersMsg{ctx: m.ctx})
	m = searchedFor(m, true, connect.Nearby{ID: "a", Name: "desk"})
	f.asked = &connect.Asked{Name: "desk", Digits: "482913", Wait: func(ctx context.Context) (connect.Computer, error) {
		<-ctx.Done()
		return connect.Computer{}, errors.New("the connection closed")
	}}
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m, cmd = m.Update(cmd())
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m, _ = m.Update(cmd())
	if m.asked != nil || m.busy != "" || m.note != "" {
		t.Errorf("%+v, busy %q, says %q", m.asked, m.busy, m.note)
	}
}

func TestADiscoveryDoesNotMoveSomeoneWhoHasBegun(t *testing.T) {
	m, _ := connectScreen(t)
	m, _ = m.Update(computersMsg{ctx: m.ctx})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	at := m.at
	if m = searchedFor(m, true, connect.Nearby{ID: "a", Name: "desk"}); m.at != at {
		t.Errorf("moved from %q to %q", at, m.at)
	}
}

func TestAPairedComputerIsNotOfferedAgainUnlessItForgot(t *testing.T) {
	m, _ := connectScreen(t)
	m, _ = m.Update(computersMsg{ctx: m.ctx, known: []connect.Computer{{ID: "a", Name: "desk"}}})
	m = searchedFor(m, true, connect.Nearby{ID: "a", Name: "desk", Known: true})
	if len(m.found()) != 0 {
		t.Error("offered")
	}
	m.looks["a"] = computerLook{done: true, err: &connect.Error{Kind: connect.Unpaired, Message: "removed"}}
	if len(m.found()) != 1 {
		t.Error("not offered after it was removed there")
	}
}

func TestTheAddingScreensFit(t *testing.T) {
	long := strings.Repeat("The old laptop in the living room ", 3)
	h, _ := hostScreen(t)
	h = told(h, asks(long))
	c, _ := connectScreen(t)
	c, _ = c.Update(computersMsg{ctx: c.ctx})
	c = searchedFor(c, true, connect.Nearby{ID: "a", Name: long})
	waiting := c
	waiting.asked = &connect.Asked{Name: long, Digits: "482913"}
	for _, size := range [][2]int{{120, 40}, {80, 24}, {60, 20}, {40, 16}, {30, 10}} {
		h.width, h.height = size[0], size[1]
		c.width, c.height = size[0], size[1]
		waiting.width, waiting.height = size[0], size[1]
		for name, view := range map[string]string{"host": h.View(), "found": c.View(), "waiting": waiting.View()} {
			lines := strings.Split(ansi.Strip(view), "\n")
			if len(lines) > size[1] || slices.ContainsFunc(lines, func(l string) bool { return ansi.StringWidth(l) > size[0] }) {
				t.Errorf("%s does not fit %v:\n%s", name, size, view)
			}
		}
		if size[1] >= 24 {
			wantText(t, h.View(), "482 913", "▀▀█ █▀█ █▀▀ ▀▀█ █ ▀█", "Allow")
		}
	}
}

func TestLauncherSaysWhetherDevicesCanConnect(t *testing.T) {
	app := devicesApp(t)
	fake := app.devices.Host.(*fakeHost)
	model, _ := app.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	app = model.(App)
	if app.hosting == nil {
		t.Fatal("it does not watch")
	}
	for _, c := range []struct {
		status hostctl.Status
		want   string
	}{
		{hostctl.Status{Supported: true}, "Use on another device · Off"},
		{on(), "Use on another device · On"},
		{on(hostctl.Device{ID: "1", Name: "Pocket", Connected: true}), "Use on another device · On · Pocket connected"},
	} {
		go func() { fake.updates <- hostctl.Update{Status: c.status} }()
		model, _ = app.Update(app.hosting.next()())
		app = model.(App)
		wantText(t, app.View(), c.want)
		small := app.launcher
		small.width, small.height = 60, 14
		wantText(t, small.View(), c.want)
	}
	if rebuilt := app.launcher.withSessions(nil); !strings.Contains(ansi.Strip(rebuilt.View()), "Pocket connected") {
		t.Error("the state is lost when the menu is rebuilt")
	}
	model, _ = app.Update(switchScreenMsg(screenHost))
	if app = model.(App); app.hosting != nil {
		t.Error("it goes on watching behind another screen")
	}
	model, _ = app.Update(switchScreenMsg(screenLauncher))
	if model.(App).hosting == nil {
		t.Error("it does not watch again")
	}
}

func TestADisconnectedWindowSaysSoAndOffersTheWayBack(t *testing.T) {
	why := &connect.Error{Kind: connect.Disconnected, Message: "desk disconnected this device. The conversation is still open there for ten minutes, and you can go back to it"}
	model, _ := devicesApp(t).Update(windowClosedMsg{computer: connect.Computer{ID: "1", Name: "desk"}, err: why})
	app := model.(App)
	if app.screen != screenConnect || app.connect.open != "1" {
		t.Fatalf("on screen %v, at %q", app.screen, app.connect.open)
	}
	wantText(t, app.View(), "desk disconnected this device", "you can go back to it")
}

func Example_largeDigits() {
	for _, line := range largeDigits("482913") {
		fmt.Println(strings.TrimRight(line, " "))
	}
	// Output:
	// █ █ █▀█ ▀▀█   █▀█  ▀█ ▀▀█
	// ▀▀█ █▀█ █▀▀   ▀▀█   █  ▀█
	//   ▀ ▀▀▀ ▀▀▀   ▀▀▀   ▀ ▀▀▀
}
