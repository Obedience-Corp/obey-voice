package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	ansi "github.com/charmbracelet/x/ansi"

	"github.com/Obedience-Corp/obey-voice/internal/discovery"
	"github.com/Obedience-Corp/obey-voice/internal/meeting"
	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/internal/tui/anim"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/session"
)

type launcherAction int

const (
	actionContinue launcherAction = iota
	actionNew
	actionSessions
	actionMeeting
	actionRemote
	actionConnect
	actionLibrary
	actionAudiobook
	actionPersonas
	actionWorkers
	actionSettings
	actionQuit
	// Submenu actions (design WI-c8884d §2.4/§2.6).
	actionStartDefaults   // start with Settings defaults (not a named persona)
	actionStartPersona    // start a conversation bound to item.personaID
	actionCreatePersona   // jump to the Personas editor to create one
	actionMeetingStart    // today's meeting setup → record flow
	actionMeetingResume   // continue the most recent .meeting bundle
	actionMeetingSettings // Settings opened on the Meeting section
)

const defaultsPickerLabel = "Obey (default)"

type launcherItem struct {
	label      string
	hint       string
	state      string // beside the label, chosen or not
	glyph      string
	action     launcherAction
	sessionID  string
	personaID  string
	resumePath string
	// resumeRouted marks a resume target whose notes already filed, the one
	// case the CLI also declines to route a second time.
	resumeRouted bool
}

type launcherModel struct {
	cfg           *config.Config
	providers     []discovery.ProviderInfo
	cursor        int
	items         []launcherItem
	width         int
	height        int
	logoFrame     int
	reducedMotion bool
	// banner is the latest raw status string. The rail shows one parsed line;
	// older outcomes stay in notices for this process only.
	banner       string
	bannerErr    bool
	notices      []launcherNotice
	noticeSeq    int
	noticeCursor int
	noticesOpen  bool
	progressLine string
	noticeFlash  string

	// Inline submenu (persona picker / meeting split); nil = main menu.
	submenu       []launcherItem
	submenuTitle  string
	submenuCursor int

	// listPersonas feeds the New-conversation picker (injectable for tests).
	listPersonas func() ([]*persona.Profile, error)

	// computers says this app can use the user's other computers, and be
	// used from them.
	computers bool
	// hostState is whether they can connect now, and which are.
	hostState string

	// clipboard is injectable for tests; nil → system clipboard.
	clipboard clipboardBackend

	// Cached newest meeting for the Meeting submenu. Indexing walks every
	// bundle in the meetings dir and runs on the Update goroutine, while the
	// answer only moves when a meeting is recorded or routed.
	resumeEntry  meeting.BundleEntry
	resumeOK     bool
	resumeLoaded bool
}

// forgetResumeCandidate drops the cached newest meeting so the next Meeting
// submenu re-reads the index. Called where a bundle or its route status
// changed.
func (m launcherModel) forgetResumeCandidate() launcherModel {
	m.resumeLoaded = false
	return m
}

// withBanner stores the raw status and folds it into the one-line rail.
// Progress replaces the rail without entering the session log. An empty
// string leaves the log alone.
func (m launcherModel) withBanner(text string, isErr bool) launcherModel {
	m.banner = strings.TrimSpace(text)
	m.bannerErr = isErr
	if m.banner == "" {
		return m
	}
	n := parseNotice(m.banner, isErr, time.Now())
	if n.progress {
		m.progressLine = n.line
		return m
	}
	m.progressLine = ""
	m.noticeFlash = ""
	return m.pushNotice(n)
}

func newLauncher(cfg *config.Config, providers []discovery.ProviderInfo, saved ...[]session.Session) launcherModel {
	m := launcherModel{
		cfg:           cfg,
		providers:     providers,
		listPersonas:  persona.List,
		reducedMotion: anim.ReducedMotion(),
	}
	var sessions []session.Session
	if len(saved) > 0 {
		sessions = saved[0]
	}
	if len(sessions) > 0 {
		summary := strings.Join(strings.Fields(sessions[0].Summary), " ")
		label := "Continue"
		hint := summary
		if summary == "" {
			hint = "Resume the latest session"
		}
		// Keep resume summary visible in the primary label when present.
		if summary != "" {
			label = "Continue: " + summary
			hint = "Resume this session"
		}
		m.items = append(m.items, launcherItem{
			label: label, hint: hint, glyph: "↻",
			action: actionContinue, sessionID: sessions[0].ID,
		})
	}
	m.items = append(m.items, launcherItem{
		label: "New conversation", hint: "Voice + tools, fresh session", glyph: "✦",
		action: actionNew,
	})
	if len(sessions) > 0 {
		m.items = append(m.items, launcherItem{
			label: "Browse sessions", hint: "Pick a past conversation", glyph: "☰",
			action: actionSessions,
		})
	}
	// Active persona hint for the main-menu Personas entry.
	personaHint := "Switch or create voice agents"
	if m.cfg != nil {
		if name := strings.TrimSpace(m.cfg.AgentName); name != "" {
			personaHint = "Active: " + name + " · switch or create"
		}
	}
	m.items = append(m.items,
		launcherItem{
			label: "Personas", hint: personaHint, glyph: "◎",
			action: actionPersonas,
		},
		launcherItem{
			label: "Workers", hint: "View tasks · stop work · allow or disable", glyph: "◈",
			action: actionWorkers,
		},
		launcherItem{
			label: "Meeting", hint: "Record · notes · ★ bookmarks", glyph: "◉",
			action: actionMeeting,
		},
		launcherItem{
			label: "Use on another device", hint: "Talk to this computer from a phone or a browser", glyph: "⇄",
			action: actionRemote,
		},
		launcherItem{
			label: "Library", hint: "Optional ebook catalog (Calibre) · browse & audiobooks", glyph: "▤",
			action: actionLibrary,
		},
		launcherItem{
			label: "Create audiobook", hint: "Render long-form narration", glyph: "♪",
			action: actionAudiobook,
		},
		launcherItem{
			label: "Settings", hint: "Brain, TTS, voice, devices", glyph: "⚙",
			action: actionSettings,
		},
		launcherItem{
			label: "Quit", hint: "Exit " + config.CurrentProduct().Name, glyph: "✕",
			action: actionQuit,
		},
	)
	for _, notice := range demoLauncherNotices() {
		m = m.withBanner(notice, false)
	}
	return m
}

// withComputers adds using another computer, and has both ways round open the
// screens for it.
func (m launcherModel) withComputers() launcherModel {
	m.computers = true
	i := slices.IndexFunc(m.items, func(item launcherItem) bool { return item.action == actionRemote })
	if i < 0 {
		return m
	}
	m.items = slices.Clone(m.items)
	m.items[i].hint = "Talk to this computer from your others, or a phone"
	m.items = slices.Insert(m.items, i+1, launcherItem{
		label: "Connect to another computer", hint: "Use Obey Voice on one of your others, from here", glyph: "⇢",
		action: actionConnect,
	})
	return m
}

// withSessions rebuilds the session-derived entries (Continue, Browse
// sessions) and keeps everything else, the cursor's entry included.
func (m launcherModel) withSessions(saved []session.Session) launcherModel {
	var current launcherAction = -1
	if m.cursor >= 0 && m.cursor < len(m.items) {
		current = m.items[m.cursor].action
	}
	m.items = newLauncher(m.cfg, m.providers, saved).items
	if m.computers {
		m = m.withComputers()
	}
	m = m.withHostState(m.hostState)
	m.cursor = 0
	for i, item := range m.items {
		if item.action == current {
			m.cursor = i
			break
		}
	}
	return m
}

func (m launcherModel) Update(msg tea.Msg) (launcherModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height

	case noticeCopiedMsg:
		m.noticeFlash = "copied"
		if msg.err != nil {
			m.noticeFlash = "copy failed"
		}
	case tea.KeyMsg:
		if m.submenu != nil {
			return m.updateSubmenu(msg)
		}
		if m.noticesOpen {
			return m.updateNotices(msg)
		}
		switch msg.String() {
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.cursor < len(m.items)-1 {
				m.cursor++
			}
		case "enter":
			item := m.items[m.cursor]
			switch item.action {
			case actionContinue:
				return m, func() tea.Msg { return startPipelineMsg{sessionID: item.sessionID} }
			case actionNew:
				return m.openPersonaPicker()
			case actionSessions:
				return m, func() tea.Msg { return switchScreenMsg(screenSessions) }
			case actionMeeting:
				return m.openMeetingMenu(), nil
			case actionRemote:
				if m.computers {
					return m, func() tea.Msg { return switchScreenMsg(screenHost) }
				}
				return m, func() tea.Msg { return switchScreenMsg(screenRemote) }
			case actionConnect:
				return m, func() tea.Msg { return switchScreenMsg(screenConnect) }
			case actionLibrary:
				return m, func() tea.Msg { return switchScreenMsg(screenLibrary) }
			case actionAudiobook:
				return m, func() tea.Msg { return switchScreenMsg(screenAudiobook) }
			case actionPersonas:
				return m, func() tea.Msg { return switchScreenMsg(screenPersonas) }
			case actionWorkers:
				return m, func() tea.Msg { return switchScreenMsg(screenWorkers) }
			case actionSettings:
				return m, func() tea.Msg { return switchScreenMsg(screenSettings) }
			case actionQuit:
				return m, func() tea.Msg { return quitMsg{} }
			}
		case "n":
			if len(m.notices) > 0 {
				m.noticesOpen = true
				m.noticeCursor = 0
				m.noticeFlash = ""
			}
		case "q":
			return m, func() tea.Msg { return quitMsg{} }
		}
	}
	return m, nil
}

// updateSubmenu drives the inline persona picker / meeting split menu.
func (m launcherModel) updateSubmenu(msg tea.KeyMsg) (launcherModel, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.submenuCursor > 0 {
			m.submenuCursor--
		}
	case "down", "j":
		if m.submenuCursor < len(m.submenu)-1 {
			m.submenuCursor++
		}
	case "esc", "q":
		m.closeSubmenu()
	case "enter":
		item := m.submenu[m.submenuCursor]
		m.closeSubmenu()
		switch item.action {
		case actionStartDefaults:
			return m, func() tea.Msg { return startDefaultsMsg() }
		case actionStartPersona:
			return m, func() tea.Msg {
				return startPipelineMsg{personaID: item.personaID, personaName: item.label}
			}
		case actionCreatePersona:
			return m, func() tea.Msg { return switchScreenMsg(screenPersonas) }
		case actionMeetingStart:
			return m, func() tea.Msg { return switchScreenMsg(screenMeetingSetup) }
		case actionMeetingResume:
			if item.resumePath == "" {
				return m, nil
			}
			// Mirror the CLI: only a meeting that already filed skips routing.
			// Anything else follows meeting.route.mode like a fresh recording,
			// so ask/auto users still get their notes delivered after a resume.
			plan := ""
			if item.resumeRouted {
				plan = routePlanLocal
			}
			return m, func() tea.Msg {
				return startMeetingMsg{
					Description: item.hint,
					ResumePath:  item.resumePath,
					RoutePlan:   plan,
				}
			}
		case actionMeetingSettings:
			return m, func() tea.Msg { return openSettingsSectionMsg{section: sectionMeeting} }
		}
	}
	return m, nil
}

func (m *launcherModel) closeSubmenu() {
	m.submenu = nil
	m.submenuTitle = ""
	m.submenuCursor = 0
}

// openPersonaPicker starts with the complete saved Obey persona. Other personas follow
// (the active one marked), then a create shortcut. A listing failure still
// starts with those defaults rather than blocking the user.
func (m launcherModel) openPersonaPicker() (launcherModel, tea.Cmd) {
	list := m.listPersonas
	if list == nil {
		list = persona.List
	}
	profiles, err := list()
	if err != nil {
		return m, func() tea.Msg { return startDefaultsMsg() }
	}
	active := ""
	if m.cfg != nil {
		active = persona.ActiveID(m.cfg)
	}
	m.submenuTitle = "New conversation"
	m.submenuCursor = 0
	var defaultProfile *persona.Profile
	for _, p := range profiles {
		if p != nil && p.ID == persona.DefaultID() {
			defaultProfile = p
			break
		}
	}
	if defaultProfile == nil {
		for _, p := range persona.Builtins(m.cfg) {
			if p.ID == persona.DefaultID() {
				defaultProfile = p
				break
			}
		}
	}
	m.submenu = []launcherItem{{
		label:  defaultsPickerLabel,
		hint:   m.defaultsHint(defaultProfile),
		glyph:  "★",
		action: actionStartDefaults,
	}}
	if defaultProfile != nil && strings.TrimSpace(defaultProfile.DisplayName) != "" {
		m.submenu[0].label = defaultProfile.DisplayName + " (default)"
	}
	for _, p := range profiles {
		if p == nil || p.Inactive || p.ID == persona.DefaultID() {
			continue
		}
		label := p.DisplayName
		if label == "" {
			label = p.ID
		}
		hint := strings.TrimSpace(strings.TrimSpace(p.TTS.Provider) + " " + strings.TrimSpace(p.TTS.Voice))
		glyph := "·"
		if p.ID == active {
			glyph = "✓"
			if hint != "" {
				hint += " · active"
			} else {
				hint = "active"
			}
		}
		m.submenu = append(m.submenu, launcherItem{
			label: label, hint: hint, glyph: glyph,
			action: actionStartPersona, personaID: p.ID,
		})
	}
	m.submenu = append(m.submenu, launcherItem{
		label: "+ Create persona…", hint: "Name, prompt, model & voice", glyph: "✦",
		action: actionCreatePersona,
	})
	return m, nil
}

// defaultsHint names the actual persona stack, including inherited Settings.
func (m launcherModel) defaultsHint(profile *persona.Profile) string {
	if m.cfg == nil {
		m.cfg = &config.Config{}
	} else {
		m.cfg = m.cfg.Clone()
	}
	if profile != nil {
		persona.Apply(m.cfg, profile)
	}
	brain := strings.TrimSpace(m.cfg.BrainProvider)
	model := m.activeModel()
	line := "Saved persona"
	if brain != "" {
		if model != "" && model != "default" {
			line += " · " + brain + " " + model
		} else {
			line += " · " + brain
		}
	}
	tts := activeTTSProvider(m.cfg)
	voice := strings.TrimPrefix(ttsEffectiveVoiceLabel(m.cfg), "voice ")
	if tts != "" {
		line += " · " + tts
		if voice != "" {
			line += " " + voice
		}
	}
	return line
}

// startDefaultsMsg starts the saved Obey persona, including its model and voice.
func startDefaultsMsg() startPipelineMsg {
	return startPipelineMsg{personaID: StartDefaultsID, personaName: persona.DefaultDisplayName}
}

// openMeetingMenu splits Meeting into start vs settings (design §2.6).
func (m launcherModel) openMeetingMenu() launcherModel {
	m.submenuTitle = "Meeting"
	m.submenuCursor = 0
	resumeHint := "No previous meeting"
	resumePath := ""
	resumeRouted := false
	if entry, ok := m.resumeCandidate(); ok {
		resumeHint = entry.Description
		if resumeHint == "" {
			resumeHint = entry.ID
		}
		resumePath = entry.Bundle
		resumeRouted = entry.Route != nil && entry.Route.Status == meeting.RouteStatusRouted
	}
	m.submenu = []launcherItem{
		{label: "Start meeting", hint: "Record · notes · ★ bookmarks", glyph: "◉", action: actionMeetingStart},
		{label: "Resume last meeting", hint: resumeHint, glyph: "↺", action: actionMeetingResume,
			resumePath: resumePath, resumeRouted: resumeRouted},
		{label: "Meeting settings", hint: "Note routing · destinations", glyph: "⚙", action: actionMeetingSettings},
	}
	return m
}

// resumeCandidate is the newest meeting, indexed once per change.
func (m *launcherModel) resumeCandidate() (meeting.BundleEntry, bool) {
	if m.resumeLoaded {
		return m.resumeEntry, m.resumeOK
	}
	if m.cfg == nil {
		return meeting.BundleEntry{}, false
	}
	m.resumeEntry, m.resumeOK = meeting.ResolveResumeRef(
		context.Background(), config.MeetingsDirFrom(m.cfg), "last")
	m.resumeLoaded = true
	return m.resumeEntry, m.resumeOK
}

// visibleItems returns the list and cursor the views should render.
func (m launcherModel) visibleItems() ([]launcherItem, int) {
	if m.submenu != nil {
		return m.submenu, m.submenuCursor
	}
	return m.items, m.cursor
}

func (m launcherModel) View() string {
	width := m.width
	if width <= 0 {
		width = 80
	}
	if m.height > 0 && m.height < 16 {
		return m.compactView(width)
	}
	return m.fullView(width)
}

// brandPlate is the front door: the presence mark beside the wordmark.
//
// The rings turn gently while the launcher is visible. App owns the timer so
// leaving the menu or shrinking away the mark stops the redraw loop.
func (m launcherModel) brandPlate(width int) string {
	running := config.CurrentProduct()
	wordmark := lipgloss.NewStyle().Bold(true).Foreground(colorAccent).Render(strings.ToUpper(running.Name))
	lines := []string{wordmark}
	if running.Tagline != "" {
		lines = append(lines, lipgloss.NewStyle().Foreground(colorDim).Italic(true).Render(running.Tagline))
	}
	plate := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colorAccent).
		Padding(0, 2).
		Render(lipgloss.JoinVertical(lipgloss.Left, lines...))

	rows := m.markRows(width)
	if rows == 0 {
		return plate
	}
	mark := strings.Join(anim.Orb(m.logoFrame, rows, orbStyles(), m.reducedMotion), "\n")
	return lipgloss.JoinHorizontal(lipgloss.Center, mark, "  ", plate)
}

// markRows leaves the mark out where it would push the menu off the screen.
func (m launcherModel) markRows(width int) int {
	rows := launcherMarkRows(width, m.height)
	// The chips, the hint, the help and the lines between.
	around := 7
	if m.noticeRail(width) != "" {
		around += 2
	}
	if rows+around+len(m.items) > m.height {
		return 0
	}
	return rows
}

// launcherMarkRows sizes the mark, or drops it when the terminal cannot spare
// the room the menu needs.
func launcherMarkRows(width, height int) int {
	// Seven rows is the floor: below that the four concentric arcs merge into
	// a blob, and a blurred logo is worse than none. A tall terminal gets the
	// crisper nine.
	switch {
	case height >= 30 && width >= 76:
		return 9
	case height >= 24 && width >= 66:
		return 7
	default:
		return 0
	}
}

func (m launcherModel) fullView(width int) string {
	var b strings.Builder

	b.WriteString(m.brandPlate(width))
	b.WriteString("\n\n")

	// Status chips
	brainStatus := m.cfg.BrainProvider
	for _, p := range m.providers {
		if p.Name == m.cfg.BrainProvider && !p.Available {
			brainStatus += " !"
		}
	}
	// The ninth site of the substitution config.TTSVoiceFor owns: this chip
	// hand-rolled it behind a kokoro guard, so an audio8 stack read "voice
	// model-native" instead of the reference or the registered name it speaks.
	voiceLabel := ttsEffectiveVoiceLabel(m.cfg)
	chips := lipgloss.JoinHorizontal(lipgloss.Center,
		chipStyle.Render("brain "+brainStatus),
		" ",
		chipMutedStyle.Render("model "+m.activeModel()),
		" ",
		chipMutedStyle.Render(ttsBadgeLabel(m.cfg)),
		" ",
		chipMutedStyle.Render(voiceLabel),
	)
	b.WriteString(ansi.Truncate(chips, width, "…"))
	b.WriteString("\n\n")

	if rail := m.noticeRail(width); rail != "" {
		b.WriteString(rail)
		b.WriteString("\n\n")
	}
	if m.noticesOpen {
		return m.finishNoticeView(b.String(), width)
	}

	// Menu width
	menuWidth := width - 2
	if menuWidth > 58 {
		menuWidth = 58
	}
	if menuWidth < 24 {
		menuWidth = max(width-1, 16)
	}

	sel := lipgloss.NewStyle().
		Bold(true).
		Foreground(colorBg).
		Background(colorAccent).
		Width(menuWidth).
		Padding(0, 1)
	idle := lipgloss.NewStyle().
		Foreground(colorNormal).
		Width(menuWidth).
		Padding(0, 1)
	hint := lipgloss.NewStyle().
		Foreground(colorDim).
		Width(menuWidth).
		PaddingLeft(4)

	items, cursor := m.visibleItems()
	if m.submenuTitle != "" && m.submenu != nil {
		b.WriteString(headerStyle.Render(ansi.Truncate("  "+m.submenuTitle, width, "…")))
		b.WriteString("\n")
	}
	for i, item := range items {
		g := item.glyph
		if g == "" {
			g = "·"
		}
		label := fmt.Sprintf("%s  %s", g, item.stated())
		if i == cursor {
			b.WriteString(sel.Render(ansi.Truncate(label, menuWidth-2, "…")))
			b.WriteString("\n")
			if item.hint != "" {
				b.WriteString(hint.Render(ansi.Truncate(item.hint, menuWidth-4, "…")))
				b.WriteString("\n")
			}
		} else {
			b.WriteString(idle.Render(ansi.Truncate(label, menuWidth-2, "…")))
			b.WriteString("\n")
		}
	}

	help := "  ↑/↓ navigate   enter select   q quit"
	switch {
	case m.submenu != nil:
		help = "  ↑/↓ navigate   enter select   esc back"
	case len(m.notices) > 0:
		help = "  ↑/↓ navigate   enter select   n notices   q quit"
	}
	b.WriteString("\n")
	b.WriteString(dimStyle.Render(ansi.Truncate(help, width, "…")))
	b.WriteString("\n")
	return b.String()
}

func (m launcherModel) compactView(width int) string {
	var b strings.Builder
	b.WriteString(ansi.Truncate(headerStyle.Render("  "+strings.ToUpper(config.CurrentProduct().Name)), width, "…"))
	b.WriteString("\n")
	if rail := m.noticeRail(width); rail != "" {
		b.WriteString(rail)
		b.WriteString("\n")
	}
	if m.noticesOpen {
		return m.finishNoticeView(b.String(), width)
	}

	items, cursor := m.visibleItems()
	visible := max(m.height-3, 1)
	start := min(max(cursor-visible/2, 0), max(len(items)-visible, 0))
	end := min(start+visible, len(items))
	for i := start; i < end; i++ {
		item := items[i]
		if i == cursor {
			line := lipgloss.NewStyle().
				Bold(true).
				Foreground(colorBg).
				Background(colorAccent).
				Render(" ▸ " + item.stated() + " ")
			b.WriteString(ansi.Truncate(line, width, "…") + "\n")
		} else {
			b.WriteString(ansi.Truncate(dimStyle.Render("   "+item.stated()), width, "…") + "\n")
		}
	}
	help := "  ↑/↓ · enter · q"
	if len(m.notices) > 0 {
		help = "  ↑/↓ · enter · n · q"
	}
	b.WriteString(dimStyle.Render(ansi.Truncate(help, width, "…")))
	b.WriteString("\n")
	return b.String()
}

// finishNoticeView appends a notice browser that fits the lines still free
// in the terminal. A trailing newline on prefix counts as a used line.
func (m launcherModel) finishNoticeView(prefix string, width int) string {
	maxLines := 0
	if m.height > 0 {
		maxLines = m.height - 1 - strings.Count(prefix, "\n")
		if maxLines < 1 {
			maxLines = 1
		}
	}
	return prefix + m.noticeBrowser(width, maxLines)
}

func (m launcherModel) activeModel() string {
	switch m.cfg.BrainProvider {
	case "ollama":
		if m.cfg.OllamaModel != "" {
			return m.cfg.OllamaModel
		}
	case "grok":
		if m.cfg.GrokModel != "" {
			return m.cfg.GrokModel
		}
	case "claude":
		if m.cfg.ClaudeModel != "" {
			return m.cfg.ClaudeModel
		}
	case "cursor":
		if m.cfg.CursorModel != "" {
			return m.cfg.CursorModel
		}
	case "muse-spark":
		if m.cfg.MuseSparkModel != "" {
			return m.cfg.MuseSparkModel
		}
	case "codex":
		if m.cfg.CodexModel != "" {
			return m.cfg.CodexModel
		}
	case "pi":
		if m.cfg.PiModel != "" {
			return m.cfg.PiModel
		}
	}
	return "default"
}
