package tui

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/connect"
	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// connectModel is "Connect to another computer": the computers this one can
// use, and adding one.
type connectModel struct {
	computers OtherComputers
	ctx       context.Context
	stop      context.CancelFunc
	cfg       *config.Config
	save      func(key string, value any) error

	width, height int
	known         []connect.Computer
	listed        bool
	looks         map[string]computerLook
	turn          map[string]int // of the question to a computer that counts
	at            string
	open          string // the computer whose choices are shown
	allSaved      bool   // of that computer
	form          [3]textinput.Model
	busy          string
	cancelBusy    context.CancelFunc
	typeOnly      bool
	nearby        <-chan connect.Search
	search        connect.Search
	asked         *connect.Asked // waits for the person at the other computer
	allowed       string         // the computer that has just allowed this one
	byCode        bool           // the address and code are shown
	touched       bool           // the person has chosen or moved
	note          string
	noteErr       bool
}

// computerLook is the last answer of a computer.
type computerLook struct {
	done  bool
	there connect.There
	err   error
}

func (l computerLook) kind() connect.Kind {
	if why, ok := errors.AsType[*connect.Error](l.err); ok {
		return why.Kind
	}
	return ""
}

type (
	computersMsg struct {
		ctx   context.Context
		known []connect.Computer
		err   error
	}
	computerLookedMsg struct {
		ctx  context.Context
		id   string
		turn int
		computerLook
	}
	computerPairedMsg struct {
		ctx      context.Context
		given    context.Context // ends when the person gives up
		computer connect.Computer
		err      error
	}
	computerOpenedMsg struct {
		ctx context.Context
		to  *connect.Conversation
		err error
	}
)

const (
	fieldAddress = iota
	fieldCode
	fieldName
)

const (
	connectRowPair  = "pair"
	connectRowEcho  = "echo"
	connectRowSound = "sound"
	connectRowStop  = "stop"
	connectField    = "field "
	connectBack     = "return "
	connectNew      = "new "
	connectSaved    = "saved "
	connectMore     = "more"
	connectForget   = "forget "
)

func fieldKey(i int) string { return connectField + strconv.Itoa(i) }

const (
	listComputersEvery = 2 * time.Second
	lookEvery          = 4 * time.Second
	// savedShown is how many saved conversations are listed at first.
	savedShown = 5
)

func newConnectScreen(ctx context.Context, computers OtherComputers, cfg *config.Config, save func(string, any) error) connectModel {
	if ctx == nil {
		ctx = context.Background()
	}
	m := connectModel{computers: computers, cfg: cfg, save: save, looks: make(map[string]computerLook), turn: make(map[string]int)}
	m.ctx, m.stop = context.WithCancel(ctx)
	m.nearby = computers.Nearby(m.ctx)
	for i, placeholder := range []string{"desk.local or 192.168.1.20", "482913-XXXX-XXXX-XXXX-XXXX", ""} {
		m.form[i] = textinput.New()
		m.form[i].Prompt = ""
		m.form[i].Placeholder = placeholder
		m.form[i].PlaceholderStyle = dimStyle
	}
	m.form[fieldName].SetValue(computers.DeviceName())
	m.form[fieldName].CharLimit = 48
	return m
}

func (m *connectModel) close() {
	if m.stop != nil {
		m.stop()
	}
}

func (m *connectModel) say(note string, isErr bool) { m.note, m.noteErr = note, isErr }

func (m connectModel) list(after time.Duration) tea.Cmd {
	ctx, computers := m.ctx, m.computers
	return func() tea.Msg {
		if !waitFor(ctx, after) {
			return nil
		}
		known, err := computers.List()
		return computersMsg{ctx, known, err}
	}
}

func (m connectModel) look(id string, after time.Duration) tea.Cmd {
	ctx, computers := m.ctx, m.computers
	m.turn[id]++
	turn := m.turn[id]
	return func() tea.Msg {
		if !waitFor(ctx, after) {
			return nil
		}
		there, err := computers.Look(ctx, id)
		return computerLookedMsg{ctx, id, turn, computerLook{true, there, err}}
	}
}

func waitFor(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return ctx.Err() == nil
	}
}

func (m *connectModel) focus() tea.Cmd {
	var cmd tea.Cmd
	for i := range m.form {
		if m.at == fieldKey(i) {
			if !m.form[i].Focused() {
				cmd = m.form[i].Focus()
			}
		} else {
			m.form[i].Blur()
		}
	}
	return cmd
}

// settle keeps the cursor on something, once what it was on may have gone.
func (m *connectModel) settle() {
	rows, at := m.rows(), m.at
	there := func(key string) bool {
		return slices.ContainsFunc(rows, func(r setupRow) bool { return r.key == key })
	}
	if !there(at) {
		m.at = setupRowBack
		if there(hostDevice + m.open) {
			m.at = hostDevice + m.open
		}
	}
}

func (m connectModel) typing() bool {
	return slices.ContainsFunc(m.form[:], func(f textinput.Model) bool { return f.Focused() })
}

func (m connectModel) Update(msg tea.Msg) (connectModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		for i := range m.form {
			m.form[i].Width = min(max(m.width-28, 8), 44)
		}
		return m, nil
	case computersMsg:
		if msg.ctx != m.ctx {
			return m, nil
		}
		return m.onList(msg)
	case computerLookedMsg:
		if msg.ctx != m.ctx || msg.turn != m.turn[msg.id] || !m.has(msg.id) || m.ctx.Err() != nil {
			return m, nil
		}
		return m.onLook(msg)
	case computerPairedMsg:
		if msg.ctx != m.ctx {
			return m, nil
		}
		return m.onPaired(msg)
	case nearbyMsg:
		return m.onNearby(msg)
	case computerAskedMsg:
		return m.onAsked(msg)
	case tea.KeyMsg:
		return m.onKey(msg)
	}
	var cmds []tea.Cmd
	for i := range m.form {
		var cmd tea.Cmd
		m.form[i], cmd = m.form[i].Update(msg)
		cmds = append(cmds, cmd)
	}
	return m, tea.Batch(cmds...)
}

func (m connectModel) has(id string) bool {
	return slices.ContainsFunc(m.known, func(c connect.Computer) bool { return c.ID == id })
}

func (m connectModel) onList(msg computersMsg) (connectModel, tea.Cmd) {
	again := m.list(listComputersEvery)
	if msg.err != nil {
		m.say(problemText(msg.err), true)
		return m, again
	}
	first := !m.listed
	before := m.known
	m.known, m.listed = msg.known, true
	cmds := []tea.Cmd{again}
	for _, c := range m.known {
		if !slices.ContainsFunc(before, func(b connect.Computer) bool { return b.ID == c.ID }) {
			cmds = append(cmds, m.look(c.ID, 0))
		}
	}
	if first && m.at == "" {
		m.at = connectByCode
		if found := m.found(); len(found) > 0 {
			m.at = connectNear + found[0].ID
		}
		if len(m.known) > 0 {
			m.at = hostDevice + m.known[0].ID
		}
		if len(m.known) == 1 {
			m.open = m.known[0].ID
		}
	}
	m.settle()
	cmds = append(cmds, m.focus())
	return m, tea.Batch(cmds...)
}

func (m connectModel) onLook(msg computerLookedMsg) (connectModel, tea.Cmd) {
	waited := m.looks[msg.id].kind() == connect.NotAllowed || m.allowed == msg.id
	m.looks[msg.id] = msg.computerLook
	if waited && msg.err == nil {
		m.allowed = ""
		m.say(plainName(msg.there.Computer.Name)+" allows this device", false)
		if m.at == hostDevice+msg.id {
			m.open = msg.id
			m.at = connectNew + msg.id
		}
	}
	m.settle()
	return m, m.look(msg.id, lookEvery)
}

func (m connectModel) onPaired(msg computerPairedMsg) (connectModel, tea.Cmd) {
	if msg.given.Err() != nil {
		return m, nil
	}
	if msg.err != nil {
		return m.notAdded(msg.err)
	}
	if m.asked != nil {
		m.allowed = msg.computer.ID
	}
	m.done()
	m.byCode = false
	m.form[fieldAddress].SetValue("")
	m.form[fieldCode].SetValue("")
	m.known = append(slices.DeleteFunc(slices.Clone(m.known), func(c connect.Computer) bool { return c.ID == msg.computer.ID }), msg.computer)
	delete(m.looks, msg.computer.ID)
	m.open, m.at = msg.computer.ID, hostDevice+msg.computer.ID
	return m, tea.Batch(m.focus(), m.look(msg.computer.ID, 0))
}

func (m *connectModel) done() {
	m.busy, m.asked = "", nil
	if m.cancelBusy != nil {
		m.cancelBusy()
		m.cancelBusy = nil
	}
}

func (m connectModel) onKey(msg tea.KeyMsg) (connectModel, tea.Cmd) {
	m.touched = true
	if msg.Paste {
		if m, cmd, ok := m.takeCommand(string(msg.Runes)); ok {
			return m, cmd
		}
	}
	if step := setupStep(msg, m.typing()); step != 0 {
		m.at = moveSetup(m.rows(), m.at, step)
		m.say("", false)
		return m, m.focus()
	}
	switch msg.String() {
	case "esc":
		if m.busy != "" {
			m.done()
			m.settle()
			return m, nil
		}
		return m, hostBack
	case "enter":
		return m.choose()
	}
	for i := range m.form {
		if !m.form[i].Focused() {
			continue
		}
		var cmd tea.Cmd
		m.form[i], cmd = m.form[i].Update(msg)
		if i == fieldName {
			return m, cmd
		}
		// The whole command that the other computer shows, or its two parts
		// in the wrong places.
		if address, code := connect.ParsePairing(m.form[i].Value()); code != "" && (address != "" || i == fieldAddress) {
			m.form[fieldCode].SetValue(code)
			if address != "" || i == fieldAddress {
				m.form[fieldAddress].SetValue(address)
			}
			m.at = connectRowPair
			if address == "" {
				m.at = fieldKey(fieldAddress)
			}
			return m, tea.Batch(cmd, m.focus())
		}
		return m, cmd
	}
	return m, nil
}

func (m connectModel) choose() (connectModel, tea.Cmd) {
	switch m.at {
	case setupRowBack:
		return m, hostBack
	case connectRowStop:
		m.done()
		m.at = setupRowBack
		return m, nil
	case connectByCode:
		m.byCode, m.at = true, fieldKey(fieldAddress)
		return m, m.focus()
	case connectRowSound:
		m.typeOnly = !m.typeOnly
		return m, nil
	case connectRowEcho:
		return m.setEcho(), nil
	}
	if m.busy != "" {
		return m, nil
	}
	if m.at == fieldKey(fieldName) {
		m.at = moveSetup(m.rows(), m.at, 1)
		return m, m.focus()
	}
	for _, n := range m.found() {
		if m.at == connectNear+n.ID {
			return m.ask(n)
		}
	}
	if m.at == connectRowPair || strings.HasPrefix(m.at, connectField) {
		address, code := strings.TrimSpace(m.form[fieldAddress].Value()), strings.TrimSpace(m.form[fieldCode].Value())
		switch {
		case address != "" && code != "":
			return m.pair(address, code)
		case m.at == connectRowPair && address == "":
			m.at = fieldKey(fieldAddress)
			m.say("Type the address that the other computer shows", true)
		case m.at == connectRowPair:
			m.at = fieldKey(fieldCode)
			m.say("Type the code that the other computer shows", true)
		default:
			m.at = moveSetup(m.rows(), m.at, 1)
		}
		return m, m.focus()
	}
	if m.at == connectMore {
		m.allSaved = true
		return m, nil
	}
	for _, c := range m.known {
		if m.at == hostDevice+c.ID {
			m.allSaved = false
			if m.open == c.ID {
				m.open = ""
			} else {
				m.open = c.ID
			}
			return m, nil
		}
		if m.at == connectForget+c.ID {
			if err := m.computers.Forget(c.ID); err != nil {
				m.say(problemText(err), true)
				return m, nil
			}
			m.known = slices.DeleteFunc(slices.Clone(m.known), func(k connect.Computer) bool { return k.ID == c.ID })
			m.say(plainName(c.Name)+" is forgotten. It still lists this device until you remove it there", false)
			m.settle()
			return m, nil
		}
	}
	computers, id, typed := m.computers, m.open, m.typeOnly
	if m.at == connectNew+id {
		return m.start("Opening a conversation…", func(ctx context.Context) (*connect.Conversation, error) {
			return computers.Start(ctx, id, host.StartRequest{Text: typed})
		})
	}
	if conversation, ok := strings.CutPrefix(m.at, connectBack); ok {
		return m.start("Going back to it…", func(ctx context.Context) (*connect.Conversation, error) {
			return computers.Return(ctx, id, conversation)
		})
	}
	if saved, ok := strings.CutPrefix(m.at, connectSaved); ok {
		return m.start("Opening it…", func(ctx context.Context) (*connect.Conversation, error) {
			return computers.Start(ctx, id, host.StartRequest{Resume: saved, Text: typed})
		})
	}
	return m, nil
}

func (m connectModel) begin(what string) (connectModel, context.Context) {
	ctx, cancel := context.WithCancel(m.ctx)
	m.busy, m.cancelBusy = what, cancel
	m.say("", false)
	return m, ctx
}

func (m connectModel) pair(address, code string) (connectModel, tea.Cmd) {
	m, ctx := m.begin("Pairing…")
	computers, own, device := m.computers, m.ctx, m.device()
	return m, func() tea.Msg {
		computer, err := computers.Pair(ctx, address, code, device)
		return computerPairedMsg{own, ctx, computer, err}
	}
}

func (m connectModel) start(what string, open func(context.Context) (*connect.Conversation, error)) (connectModel, tea.Cmd) {
	m, ctx := m.begin(what)
	return m, func() tea.Msg {
		to, err := open(ctx)
		return computerOpenedMsg{ctx, to, err}
	}
}

// onComputerOpened has the window take over, unless the person has given up
// on it. The conversation then waits there to be gone back to.
func (a App) onComputerOpened(msg computerOpenedMsg) (tea.Model, tea.Cmd) {
	if a.screen != screenConnect || msg.ctx.Err() != nil {
		return a, nil
	}
	a.connect.done()
	if msg.err != nil {
		a.connect.say(problemText(msg.err), true)
		return a, nil
	}
	return a, a.openWindow(msg.to, !a.connect.typeOnly)
}

func (m connectModel) echoRemoved() bool {
	return m.cfg != nil && config.VoiceFrontendOf(m.cfg) != config.VoiceFrontendOff
}

// setEcho turns this computer's echo removal on or off. The row in Settings
// writes the older of the two keys; a file that has the newer one goes by it.
func (m connectModel) setEcho() connectModel {
	on := !m.echoRemoved()
	front := config.VoiceFrontendOff
	if on {
		front = config.VoiceFrontendNLMS
	}
	err := m.save("voice_frontend_enabled", on)
	if err == nil {
		var saved *config.Config
		if saved, err = config.LoadWithoutHooks(); err == nil && (config.VoiceFrontendOf(saved) != config.VoiceFrontendOff) != on {
			err = m.save("voice_frontend", front)
		}
	}
	if err != nil {
		m.say("Not saved: "+err.Error(), true)
		return m
	}
	m.cfg.VoiceFrontendEnabled, m.cfg.VoiceFrontend = on, front
	return m
}

func (m connectModel) rows() []setupRow {
	rows := []setupRow{setupText("Use another of your computers from here. You talk and type at this one, and everything else runs there.")}
	if !m.listed {
		return append(rows, setupText("Looking…"), setupRow{key: setupRowBack, label: "Back"})
	}
	if m.asked != nil {
		return append(m.askedRows(), setupRow{key: setupRowBack, label: "Back"})
	}
	if len(m.known) > 0 {
		rows = append(rows, setupHeading("Computers"))
	}
	for _, c := range m.known {
		rows = append(rows, m.computerRows(c)...)
	}
	rows = append(rows, m.nearbyRows()...)
	if m.byCode {
		rows = append(rows, setupHeading("Use an address and code"),
			setupText("On that computer choose Use on another device, then Use an address and code instead."),
			setupRow{key: fieldKey(fieldAddress), label: "Address", input: &m.form[fieldAddress], hint: "The line that Copy address and code gives can be pasted here whole."},
			setupRow{key: fieldKey(fieldCode), label: "Code", input: &m.form[fieldCode]},
			setupRow{key: connectRowPair, label: "Pair"})
	}
	if m.busy != "" {
		rows = append(rows, setupRow{key: connectRowStop, label: "Stop", value: m.busy, mark: warningStyle})
	}
	rows = append(rows, setupRow{}, setupRow{key: fieldKey(fieldName), label: "Call this device", input: &m.form[fieldName], hint: "What the other computer calls it."})
	sound, soundMark := setupOnOff(!m.typeOnly)
	echo, echoMark := setupOnOff(m.echoRemoved())
	return append(rows, setupHeading("Sound on this computer"),
		setupRow{key: connectRowSound, label: "Talk and listen here", value: sound, mark: soundMark,
			hint: "Off is typing only: the microphone and speaker here are not used."},
		setupRow{key: connectRowEcho, label: "Remove echo", value: echo, mark: echoMark,
			hint: "Needed to interrupt by voice, unless you wear headphones: it keeps the microphone from hearing the speaker."},
		setupRow{}, setupRow{key: setupRowBack, label: "Back"})
}

func (m connectModel) computerRows(c connect.Computer) []setupRow {
	name, look := plainName(c.Name), m.looks[c.ID]
	row := setupRow{key: hostDevice + c.ID, label: name, mark: dimStyle, hint: c.Address}
	left := 0
	for _, open := range look.there.Open {
		if open.Links == 0 {
			left++
		}
	}
	why := ""
	switch {
	case !look.done:
		row.value = "looking…"
	case look.err == nil && left > 0:
		row.value, row.mark = "ready ✓ · "+countOf(left, "conversation")+" left open", statusStyle
	case look.err == nil:
		row.value, row.mark = "ready ✓", statusStyle
	case look.kind() == connect.NotAllowed:
		row.value, row.mark = "waiting to be allowed", warningStyle
		why = "Waiting for " + name + " to allow this device. Choose Allow there, under Use on another device. This goes on by itself."
	case look.kind() == connect.Unreachable:
		row.value = "does not answer"
		why = look.err.Error() + "."
	default:
		row.value, row.mark = "cannot be used", errorStyle
		why = look.err.Error() + "."
	}
	if m.open != c.ID {
		return []setupRow{row}
	}
	rows := []setupRow{row}
	if why != "" {
		text := setupText(why)
		text.indent = 2
		rows = append(rows, text)
	}
	if look.done && look.err == nil {
		rows = append(rows, m.thereRows(c, look.there)...)
	}
	return append(rows, setupRow{key: connectForget + c.ID, label: "Forget this computer", indent: 1,
		hint: "To use it again, add it again."})
}

func (m connectModel) thereRows(c connect.Computer, there connect.There) []setupRow {
	var rows []setupRow
	for _, open := range there.Open {
		if open.Links > 0 {
			continue
		}
		row := setupRow{key: connectBack + open.ID, label: "Go back to the one left open", value: "begun " + since(open.Started), mark: dimStyle, indent: 1}
		if open.Text {
			row.hint = "It is typing only."
		}
		rows = append(rows, row)
	}
	rows = append(rows, setupRow{key: connectNew + c.ID, label: "New conversation", indent: 1})
	// The one that is open here is above.
	others := slices.DeleteFunc(slices.Clone(there.Saved), func(s host.Saved) bool { return s.Yours })
	for i, saved := range others {
		if i == savedShown && !m.allSaved && len(others) > savedShown+1 {
			return append(rows, setupRow{key: connectMore, label: "Show all " + countOf(len(others), "saved conversation"), indent: 1})
		}
		row := setupRow{key: connectSaved + saved.ID, label: "↻ " + plainName(saved.Title), value: since(saved.Updated), mark: dimStyle, indent: 1,
			hint: "Saved, " + countOf(saved.Turns, "turn") + "."}
		if saved.OpenOn != "" {
			row.value = "open on " + plainName(saved.OpenOn)
		}
		rows = append(rows, row)
	}
	return rows
}

func (m connectModel) View() string {
	return viewSetup("Connect to another computer", m.rows(), m.at, m.note, m.noteErr, m.width, m.height)
}
