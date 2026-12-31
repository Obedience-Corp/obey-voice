package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
)

// hostModel is "Use on another device": this computer, used from the user's
// other devices.
type hostModel struct {
	control HostControl
	ctx     context.Context
	stop    context.CancelFunc
	updates <-chan hostctl.Update
	// clipboard is nil for the system's.
	clipboard clipboardBackend

	width, height int
	status        hostctl.Status
	known         bool // status has been read
	at            string
	open          map[string]bool // devices whose choices are shown, by ID
	turningOff    bool            // asked, with conversations open
	busy          string
	asking        bool // for a code
	port          *hostctl.PortError
	note          string
	noteErr       bool
	seen          map[string]bool // devices, by ID
	byCode        bool            // the address and code are shown
	request       *host.Request
	asked         time.Time // when it was first shown
	answered      string    // the ID of the last one answered here
	graphics      *mediaGraphics
	media         mediaState // the picture of the code to scan
}

type (
	hostUpdateMsg struct {
		from   <-chan hostctl.Update
		update hostctl.Update
		ok     bool
	}
	hostDoneMsg struct {
		note string
		err  error
	}
	hostCodeMsg struct{ err error }
)

const (
	hostRowOn      = "on"
	hostRowLogin   = "login"
	hostRowOff     = "off now"
	hostRowKeep    = "keep on"
	hostRowPort    = "port"
	hostRowAdd     = "add"
	hostRowCopy    = "copy"
	hostRowCode    = "new code"
	hostRowPhone   = "phone"
	setupRowBack   = "back"
	hostDevice     = "device "
	hostDeviceDo   = "allow "
	hostDeviceCut  = "disconnect "
	hostDeviceDrop = "remove "
)

func newHostScreen(ctx context.Context, control HostControl) hostModel {
	if ctx == nil {
		ctx = context.Background()
	}
	m := hostModel{control: control, at: hostRowOn, open: make(map[string]bool), media: mediaState{token: new(int)}}
	m.ctx, m.stop = context.WithCancel(ctx)
	m.updates = control.Watch(m.ctx)
	go control.Attend(m.ctx)
	return m
}

func (m *hostModel) close() {
	if m.stop != nil {
		m.stop()
	}
}

func (m hostModel) next() tea.Cmd {
	updates := m.updates
	return func() tea.Msg {
		update, ok := <-updates
		return hostUpdateMsg{from: updates, update: update, ok: ok}
	}
}

func (m *hostModel) say(note string, isErr bool) { m.note, m.noteErr = note, isErr }

// do runs what can take a while. It goes on when the screen is left.
func (m *hostModel) do(busy string, f func(context.Context) (string, error)) tea.Cmd {
	m.busy, m.port = busy, nil
	m.say("", false)
	ctx := context.WithoutCancel(m.ctx)
	return func() tea.Msg {
		note, err := f(ctx)
		return hostDoneMsg{note, err}
	}
}

func (m *hostModel) askCode(fresh bool) tea.Cmd {
	m.asking = true
	control, ctx := m.control, m.ctx
	return func() tea.Msg {
		_, err := control.Code(ctx, fresh)
		return hostCodeMsg{err}
	}
}

func (m hostModel) Update(msg tea.Msg) (hostModel, tea.Cmd) {
	m, cmd := m.update(msg)
	return m, tea.Batch(cmd, m.syncScan())
}

func (m hostModel) update(msg tea.Msg) (hostModel, tea.Cmd) {
	switch msg := msg.(type) {
	case mediaPlaced:
		if msg.token == m.media.token {
			m.media.placed = msg.placed
		}
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case hostUpdateMsg:
		if msg.from != m.updates || !msg.ok {
			return m, nil
		}
		return m.onStatus(msg.update)
	case hostDoneMsg:
		m.busy = ""
		m.say(msg.note, false)
		if port, ok := errors.AsType[*hostctl.PortError](msg.err); ok {
			m.port = port
		}
		if msg.err != nil {
			m.say(sentenceCase(msg.err.Error()), true)
		}
	case hostCodeMsg:
		m.asking = false
		if msg.err != nil && !errors.Is(msg.err, context.Canceled) {
			m.say(sentenceCase(msg.err.Error()), true)
		}
	case remoteCopiedMsg:
		m.say(msg.label+" copied", false)
		if msg.err != nil {
			m.say("Not copied: "+msg.err.Error(), true)
		}
	case tea.KeyMsg:
		if step := setupStep(msg, false); step != 0 {
			m.at = moveSetup(m.rows(), m.at, step)
			m.say("", false)
			return m, nil
		}
		switch msg.String() {
		case "esc":
			return m, hostBack
		case "enter":
			return m.choose()
		}
	}
	return m, nil
}

func hostBack() tea.Msg { return switchScreenMsg(screenLauncher) }

func (m hostModel) onStatus(update hostctl.Update) (hostModel, tea.Cmd) {
	if update.Err != nil {
		m.say(sentenceCase(update.Err.Error()), true)
		return m, m.next()
	}
	before, first := m.status, !m.known
	m.status, m.known = update.Status, true
	if !m.status.On || m.status.Conversations == 0 {
		m.turningOff = false
	}
	seen := make(map[string]bool, len(m.status.Devices))
	for _, d := range m.status.Devices {
		seen[d.ID] = true
		if !d.Allowed && (first || !m.seen[d.ID]) {
			// Someone is waiting at it.
			m.open[d.ID] = true
			if !first {
				m.say(plainName(d.Name)+" asks to be allowed", false)
			}
			if m.at == hostRowCopy || m.at == hostRowCode || m.at == hostRowAdd {
				m.at = hostDevice + d.ID
			}
		}
	}
	m.seen = seen
	m.onRequest()
	m.at = moveSetup(m.rows(), m.at, 0)
	cmds := []tea.Cmd{m.next()}
	// The first device is the only reason to be here.
	if m.status.On && !m.status.Nearby && !m.asking && m.status.Code == nil && len(m.status.Devices) == 0 && (first || !before.On) {
		cmds = append(cmds, m.askCode(false))
	}
	return m, tea.Batch(cmds...)
}

func (m hostModel) choose() (hostModel, tea.Cmd) {
	control := m.control
	if m.at == setupRowBack {
		return m, hostBack
	}
	if m.busy != "" || !m.known {
		return m, nil
	}
	on := func(ctx context.Context) (string, error) { return "", control.TurnOn(ctx) }
	switch m.at {
	case hostRowOn:
		switch {
		case !m.status.On:
			return m, m.do("turning on…", on)
		case m.status.Conversations > 0:
			m.turningOff = !m.turningOff
			if m.turningOff {
				m.at = hostRowKeep
			}
			return m, nil
		}
		return m, m.turnOff()
	case hostRowOff:
		m.turningOff, m.at = false, hostRowOn
		return m, m.turnOff()
	case hostRowKeep:
		m.turningOff, m.at = false, hostRowOn
	case hostRowPort:
		port := m.port.Free
		m.at = hostRowOn
		return m, m.do("turning on…", func(ctx context.Context) (string, error) {
			if err := control.OnPort(port); err != nil {
				return "", err
			}
			return on(ctx)
		})
	case hostRowLogin:
		want := !m.status.AtLogin
		return m, m.do("", func(ctx context.Context) (string, error) { return "", control.SetAtLogin(ctx, want) })
	case hostRowAdd:
		m.at = hostRowCopy
		return m, m.askCode(false)
	case hostRowByCode:
		m.byCode, m.at = true, hostRowCopy
		return m, m.askCode(false)
	case hostRowAllow:
		return m.answer(true)
	case hostRowDecline:
		return m.answer(false)
	case hostRowCode:
		return m, m.askCode(true)
	case hostRowCopy:
		if m.status.Code != nil {
			return m, copyRemoteValue(m.clipboard, "Address and code", m.status.Code.Command)
		}
	case hostRowPhone:
		return m, func() tea.Msg { return switchScreenMsg(screenRemote) }
	}
	for _, d := range m.status.Devices {
		id, name := d.ID, plainName(d.Name)
		switch m.at {
		case hostDevice + id:
			m.open[id] = !m.open[id]
		case hostDeviceDo + id:
			m.at = hostDevice + id
			if d.Allowed {
				return m, m.do("", func(context.Context) (string, error) {
					return name + " is no longer allowed", control.Disallow(id)
				})
			}
			m.open[id] = false
			return m, m.do("", func(context.Context) (string, error) { return name + " is allowed", control.Allow(id) })
		case hostDeviceCut + id:
			m.at = hostDevice + id
			return m, m.do("", func(ctx context.Context) (string, error) {
				_, err := control.Disconnect(ctx, id)
				return name + " is disconnected. It is still allowed, and can connect again", err
			})
		case hostDeviceDrop + id:
			return m, m.do("", func(context.Context) (string, error) {
				return name + " is removed. To use it again, add it again", control.Remove(id)
			})
		}
	}
	return m, nil
}

func (m *hostModel) turnOff() tea.Cmd {
	control := m.control
	return m.do("turning off…", func(ctx context.Context) (string, error) {
		ended, err := control.TurnOff(ctx)
		note := "Other devices can no longer connect"
		if ended > 0 {
			note += ". " + sentenceCase(countOf(ended, "conversation")) + " ended and saved"
		}
		return note, err
	})
}

func (m hostModel) rows() []setupRow {
	s := m.status
	var rows []setupRow
	if s.Request != nil {
		rows = append(m.requestRows(), setupRow{})
	}
	rows = append(rows, setupText("Your other computers and tablets use everything on this one: its assistant, files and tools."))
	back := setupRow{key: setupRowBack, label: "Back"}
	phone := setupRow{key: hostRowPhone, label: "Web page for a phone or a browser", hint: "The older way: a page to open in a browser, for as long as this app is open. It has its own code."}
	if !m.known {
		return append(rows, setupText("Looking…"), back)
	}
	if !s.Supported {
		return append(rows, setupText(sentenceCase(hostctl.ErrUnsupported.Error())+"."), phone, back)
	}

	value, mark := setupOnOff(s.On)
	if m.busy != "" {
		value, mark = m.busy, warningStyle
	}
	toggle := setupRow{key: hostRowOn, label: "Let my other devices connect", value: value, mark: mark,
		hint: "It runs in the background: closing this app does not stop it. Devices can connect only while this computer is awake. Only those you allow can do anything."}
	rows = append(rows, setupRow{}, toggle)
	if m.turningOff {
		rows = append(rows,
			setupRow{key: hostRowKeep, label: "Keep it on", indent: 1},
			setupRow{key: hostRowOff, label: "Turn off, and end " + countOf(s.Conversations, "conversation"), indent: 1,
				hint: "Each one is saved, and can be continued on this computer."})
	}
	if m.port != nil && m.port.Free != 0 {
		rows = append(rows, setupRow{key: hostRowPort, label: fmt.Sprintf("Use port %d instead", m.port.Free), indent: 1,
			hint: "The address you give your devices then ends in it."})
	}
	if s.LoginSupported {
		value, mark := setupOnOff(s.AtLogin)
		rows = append(rows, setupRow{key: hostRowLogin, label: "Start when I log in", value: value, mark: mark,
			hint: "Your devices can connect after a restart, without opening this app."})
	}
	switch {
	case !s.On && s.Problem != "":
		rows = append(rows, setupRow{label: "It could not start: " + s.Problem, mark: errorStyle, indent: 1})
	case s.On:
		at := "They see it as " + plainName(s.Name) + ", at " + s.Address + "."
		if s.LocalOnly {
			at = "This computer has no network now, so no other device can reach it."
		}
		rows = append(rows, setupText(at))
		if s.Problem != "" {
			rows = append(rows, setupRow{label: s.Problem, mark: errorStyle, indent: 1})
		}
		if len(s.ShellKeys) > 0 {
			rows = append(rows, setupRow{label: hostctl.KeysNote(s.ShellKeys), mark: warningStyle, indent: 1})
		}
		if s.Background {
			rows = append(rows, setupText("It runs in the background. Closing this app does not stop it."))
		} else {
			rows = append(rows, setupText("It was started in a terminal, and ends when that does."))
		}
		if s.Updated {
			rows = append(rows, setupText("Obey Voice was updated. The new version takes over when no conversation is open."))
		}
	}
	if s.On {
		rows = append(rows, m.addRows()...)
	}
	if len(s.Devices) > 0 {
		rows = append(rows, setupHeading("Your devices"))
		for _, d := range s.Devices {
			rows = append(rows, m.deviceRows(d)...)
		}
	}
	return append(rows, setupRow{}, phone, back)
}

func (m hostModel) codeRows() []setupRow {
	var rows []setupRow
	code := m.status.Code
	if code == nil {
		if m.asking {
			return append(rows, setupText("Making a code…"))
		}
		return append(rows, setupRow{key: hostRowAdd, label: "Show a code to scan or type", hint: "For one device, once."})
	}
	fresh := setupRow{key: hostRowCode, label: "New code", hint: "The one shown stops working."}
	if code.Expired() {
		return append(rows, setupRow{label: "The code has expired.", mark: warningStyle, indent: 1}, fresh)
	}
	rows = append(rows,
		setupText("On a computer, choose Connect to another computer and type these. An Obey Voice app with a camera can scan the QR code instead."),
		setupRow{label: "Address", value: code.Address, mark: normalStyle, indent: 1},
		setupRow{label: "Code", value: code.Code, mark: normalStyle, indent: 1},
		setupText("Works once, until "+strings.ToLower(code.Expires.Local().Format("3:04 PM"))+"."))
	rows = append(rows, m.scanRows(*code)...)
	return append(rows,
		setupRow{key: hostRowCopy, label: "Copy address and code, as one line to paste there"},
		fresh)
}

func (m hostModel) deviceRows(d hostctl.Device) []setupRow {
	name := plainName(d.Name)
	row := setupRow{key: hostDevice + d.ID, label: name, mark: dimStyle, hint: "Enter shows what you can do with it."}
	switch {
	case !d.Allowed:
		row.value, row.mark = "asks to be allowed", warningStyle
	case d.Connected:
		row.value, row.mark = "allowed ✓ · connected now", statusStyle
	case d.Conversations > 0:
		row.value = "allowed ✓ · left " + countOf(d.Conversations, "conversation") + " open"
	default:
		row.value = "allowed ✓ · " + since(d.LastSeen)
	}
	if !m.open[d.ID] {
		return []setupRow{row}
	}
	row.hint = "Paired " + since(d.Paired) + "."
	allow := setupRow{key: hostDeviceDo + d.ID, label: "Allow", indent: 1,
		hint: allowedMeans}
	if d.Allowed {
		allow.label = "Stop allowing it"
		allow.hint = "Its windows close now, and its conversations are saved. It stays in this list."
	}
	rows := []setupRow{row}
	if d.Connected {
		rows = append(rows, setupRow{key: hostDeviceCut + d.ID, label: "Disconnect", indent: 1,
			hint: "Its windows close now, and do not come back by themselves. What is open there waits ten minutes. It stays allowed, and can connect again."})
	}
	return append(rows, allow, setupRow{key: hostDeviceDrop + d.ID, label: "Remove", indent: 1,
		hint: "Forget it. To use it again, add it again."})
}

func (m hostModel) View() string {
	return viewSetup("Use on another device", m.rows(), m.at, m.note, m.noteErr, m.width, m.height)
}
