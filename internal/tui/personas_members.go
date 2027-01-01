package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/discussion"
	tea "github.com/charmbracelet/bubbletea"
)

// conversationMembers is who is in the live conversation as the user has it on
// screen. The host saves a change behind a persona that is still loading, so
// the list shows it at once and the newest one is what ends up saved.
type conversationMembers struct {
	current func() discussion.Settings
	set     func(context.Context, []string) error

	saving sync.Mutex
	mu     sync.Mutex
	wanted *[]string
}

type membersSavedMsg struct{ err error }

func newConversationMembers(rt *ConversationRuntime) *conversationMembers {
	if rt == nil || rt.Participation == nil || rt.SetMembers == nil || (rt.SessionCfg != nil && rt.SessionCfg.CustomAgent) {
		return nil
	}
	return &conversationMembers{current: rt.Participation, set: rt.SetMembers}
}

// ids is the members, or nil for every enabled persona.
func (c *conversationMembers) ids() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.wanted != nil {
		return slices.Clone(*c.wanted)
	}
	return c.current().Members
}

func (c *conversationMembers) choose(ctx context.Context, ids []string) tea.Cmd {
	c.mu.Lock()
	c.wanted = &ids
	c.mu.Unlock()
	return func() tea.Msg { return membersSavedMsg{err: c.save(ctx)} }
}

func (c *conversationMembers) save(ctx context.Context) error {
	c.saving.Lock()
	defer c.saving.Unlock()
	c.mu.Lock()
	wanted := c.wanted
	c.mu.Unlock()
	if wanted == nil {
		return nil
	}
	err := c.set(ctx, *wanted)
	c.mu.Lock()
	if c.wanted == wanted {
		c.wanted = nil
	}
	c.mu.Unlock()
	return err
}

func (m *conversationModel) chooseMembers(ids []string) tea.Cmd {
	if m.members == nil {
		m.commandError("choosing who is in the conversation is unavailable here")
		return nil
	}
	ctx := m.selectionCtx
	if ctx == nil {
		ctx = context.Background()
	}
	return trackedCommand(m.deps.ctx, m.deps.wg, m.members.choose(ctx, ids))
}

// inConversation drops the personas outside the conversation.
func (m *conversationModel) inConversation(profiles []*persona.Profile) []*persona.Profile {
	if m.members == nil {
		return profiles
	}
	settings := discussion.Settings{Members: m.members.ids()}
	return slices.DeleteFunc(slices.Clone(profiles), func(p *persona.Profile) bool {
		return p == nil || (!settings.Includes(p.ID) && p.ID != m.selection.PersonaID)
	})
}

func (a App) onMembersSaved(msg membersSavedMsg) (tea.Model, tea.Cmd) {
	if msg.err == nil || errors.Is(msg.err, context.Canceled) {
		return a, nil
	}
	text := "Could not change who is in the conversation: " + msg.err.Error()
	a.personas.message = text
	if a.screen != screenPersonas {
		a.conversation.commandError(text)
	}
	return a, nil
}

// useDefaultMembers has the list choose who is in new conversations.
func (m *personasModel) useDefaultMembers() {
	cfg := m.cfg
	if cfg == nil || cfg.CustomAgent {
		return
	}
	m.memberIDs = func() []string {
		if len(cfg.ConversationMembers) == 0 {
			return nil
		}
		return cfg.ConversationMembers
	}
	m.chooseMembers = func(ids []string) tea.Cmd {
		if err := config.SetAndSave("conversation_members", append([]string{}, ids...)); err != nil {
			m := membersSavedMsg{err: err}
			return func() tea.Msg { return m }
		}
		cfg.ConversationMembers = ids
		return nil
	}
}

func (m personasModel) choosesMembers() bool { return m.memberIDs != nil && m.chooseMembers != nil }

func (m personasModel) isMember(p *persona.Profile) bool {
	return p.ID == m.listActiveID() || discussion.Settings{Members: m.memberIDs()}.Includes(p.ID)
}

// memberMark is the mark before a name: who answers, who is in, who is out.
func (m personasModel) memberMark(p *persona.Profile) string {
	switch {
	case p.ID == m.listActiveID():
		return "✓ "
	case !m.choosesMembers():
		return ""
	case p.Inactive:
		return "  "
	case m.isMember(p):
		return "● "
	}
	return "○ "
}

func (m personasModel) memberLegend() string {
	if m.returnScreen == screenConversation {
		return "✓ answers · ● in this conversation · ○ out of it"
	}
	return "✓ answers · ● in new conversations · ○ out of them"
}

func (m personasModel) membersWhere() string {
	if m.returnScreen == screenConversation {
		return "this conversation"
	}
	return "new conversations"
}

func (m *personasModel) toggleMember() tea.Cmd {
	if !m.choosesMembers() || m.loadErr != "" || m.cursor < 0 || m.cursor >= len(m.items) || m.items[m.cursor] == nil {
		return nil
	}
	p := m.items[m.cursor]
	if p.Inactive {
		m.message = displayName(p) + " is inactive; press x to enable it"
		return nil
	}
	if p.ID == m.listActiveID() {
		m.message = displayName(p) + " is the one answering; press enter on another persona first"
		return nil
	}
	leaving := m.isMember(p)
	if leaving {
		m.message = displayName(p) + " is out of " + m.membersWhere()
	} else {
		m.message = displayName(p) + " is in " + m.membersWhere()
	}
	return m.chooseMembers(m.membersWith(func(other *persona.Profile) bool {
		if other.ID == p.ID {
			return !leaving
		}
		return m.isMember(other)
	}))
}

// toggleEveryone puts every enabled persona in, or only the one answering when
// they all are.
func (m *personasModel) toggleEveryone() tea.Cmd {
	if !m.choosesMembers() || m.loadErr != "" {
		return nil
	}
	everyone := m.memberIDs() == nil
	if everyone {
		m.message = "Only the one answering is in " + m.membersWhere()
	} else {
		m.message = "Everyone is in " + m.membersWhere()
	}
	return m.chooseMembers(m.membersWith(func(p *persona.Profile) bool { return !everyone || p.ID == m.listActiveID() }))
}

// membersWith lists the personas that are in, as nil when nobody enabled is
// left out, so that one created later is in too. A disabled or broken one
// keeps its place.
func (m personasModel) membersWith(in func(*persona.Profile) bool) []string {
	ids, out := []string{}, false
	for _, id := range m.memberIDs() {
		if !slices.ContainsFunc(m.items, func(p *persona.Profile) bool { return p != nil && p.ID == id }) {
			ids = append(ids, id) // its profile cannot be read just now
		}
	}
	for _, p := range m.items {
		switch {
		case p == nil:
		case p.Inactive:
			if slices.Contains(m.memberIDs(), p.ID) {
				ids = append(ids, p.ID)
			}
		case in(p):
			ids = append(ids, p.ID)
		default:
			out = true
		}
	}
	if !out {
		return nil
	}
	return ids
}

// DesktopMembers is who is in the conversation besides the one answering it.
// The "members" action changes it: persona IDs with commas between, or "all".
type DesktopMembers struct {
	Everyone bool     `json:"everyone"`
	IDs      []string `json:"ids,omitempty"`
}

func desktopMemberIDs(text string) []string {
	ids := []string{}
	for _, id := range strings.Split(text, ",") {
		if id = strings.TrimSpace(id); id == "all" {
			return nil
		} else if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}
