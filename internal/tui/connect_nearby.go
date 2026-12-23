package tui

import (
	"context"
	"runtime"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/connect"
)

const (
	connectNear   = "near "
	connectByCode = "by code"
)

type (
	nearbyMsg struct {
		from   <-chan connect.Search
		search connect.Search
		ok     bool
	}
	computerAskedMsg struct {
		given context.Context
		id    string
		asked *connect.Asked
		err   error
	}
)

func (m connectModel) nextNearby() tea.Cmd {
	from := m.nearby
	return func() tea.Msg {
		search, ok := <-from
		return nearbyMsg{from, search, ok}
	}
}

func (m connectModel) onNearby(msg nearbyMsg) (connectModel, tea.Cmd) {
	if msg.from != m.nearby || !msg.ok {
		return m, nil
	}
	m.search = msg.search
	// The first one found is what the person is here for, unless they have
	// begun something else.
	if found := m.found(); len(found) > 0 && len(m.known) == 0 && !m.touched && m.listed {
		m.at = connectNear + found[0].ID
	}
	m.settle()
	return m, tea.Batch(m.nextNearby(), m.focus())
}

// found are the computers nearby that can be added.
func (m connectModel) found() []connect.Nearby {
	return slices.DeleteFunc(slices.Clone(m.search.Found), func(n connect.Nearby) bool {
		return (n.Known || m.has(n.ID)) && m.looks[n.ID].kind() != connect.Unpaired
	})
}

func (m connectModel) nearbyRows() []setupRow {
	rows := []setupRow{setupHeading("On this network")}
	found := m.found()
	for _, n := range found {
		rows = append(rows, setupRow{key: connectNear + n.ID, label: plainName(n.Name), value: "choose to connect", mark: dimStyle,
			hint: "It asks the person there. Both computers show six digits first."})
	}
	switch {
	case !m.search.Done:
		rows = append(rows, setupText("Looking for computers…"))
	case len(found) == 0:
		text := "No other computer found yet. On it, open Obey Voice, choose Use on another device, and turn on Let my other devices connect. It has to be awake, and on the same network as this one."
		if runtime.GOOS == "darwin" {
			text += " On this Mac, System Settings > Privacy & Security > Local Network has to allow your terminal."
		}
		rows = append(rows, setupText(text))
	}
	if !m.byCode {
		rows = append(rows, setupRow{key: connectByCode, label: "Not listed? Use an address and code"})
	}
	return rows
}

// askedRows are while the person at the other computer decides.
func (m connectModel) askedRows() []setupRow {
	name := plainName(m.asked.Name)
	rows := []setupRow{setupHeading("Does " + name + " show " + spacedDigits(m.asked.Digits) + "?")}
	rows = append(rows, digitRows(m.asked.Digits, m.width, m.height)...)
	return append(rows, setupText("If it does, choose Allow there. This goes on by itself. If it shows others, choose Don't allow."),
		setupRow{key: connectRowStop, label: "Stop asking"})
}

func (m connectModel) device() string {
	if device := strings.TrimSpace(m.form[fieldName].Value()); device != "" {
		return device
	}
	return m.computers.DeviceName()
}

func (m connectModel) ask(n connect.Nearby) (connectModel, tea.Cmd) {
	m, ctx := m.begin("Asking " + plainName(n.Name) + "…")
	computers, device := m.computers, m.device()
	return m, func() tea.Msg {
		asked, err := computers.Ask(ctx, n.ID, device)
		return computerAskedMsg{ctx, n.ID, asked, err}
	}
}

func (m connectModel) onAsked(msg computerAskedMsg) (connectModel, tea.Cmd) {
	if msg.given.Err() != nil {
		return m, nil
	}
	if msg.err != nil {
		return m.notAdded(msg.err)
	}
	m.asked, m.at = msg.asked, connectRowStop
	own, given, wait := m.ctx, msg.given, msg.asked.Wait
	return m, tea.Batch(m.focus(), func() tea.Msg {
		computer, err := wait(given)
		return computerPairedMsg{ctx: own, given: given, computer: computer, err: err}
	})
}

// notAdded says why, and has the way that may still work at hand.
func (m connectModel) notAdded(err error) (connectModel, tea.Cmd) {
	m.done()
	m.say(problemText(err), true)
	switch (computerLook{err: err}).kind() {
	case connect.Older, connect.Tampered:
		m.byCode, m.at = true, fieldKey(fieldAddress)
	}
	m.settle()
	return m, m.focus()
}

// takeCommand fills in the address and code from the line that the other
// computer copies, wherever it is pasted.
func (m connectModel) takeCommand(text string) (connectModel, tea.Cmd, bool) {
	address, code := connect.ParsePairing(text)
	if address == "" || code == "" || m.busy != "" {
		return m, nil, false
	}
	m.form[fieldAddress].SetValue(address)
	m.form[fieldCode].SetValue(code)
	m.byCode, m.at = true, connectRowPair
	return m, m.focus(), true
}
