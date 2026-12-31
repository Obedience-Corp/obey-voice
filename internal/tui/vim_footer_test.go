package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Obedience-Corp/obey-voice/internal/talkhotkey"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func footerConversation(t *testing.T, width int) conversationModel {
	t.Helper()
	m := sizedConversation(t, width, 30)
	m.outputAvailable = true
	m.showThink = true
	combo, err := talkhotkey.ParseCombo("ctrl+space")
	if err != nil {
		t.Fatal(err)
	}
	m.talk = &talkState{combo: combo, registered: true}
	return m
}

func footerLine(m conversationModel) string {
	lines := strings.Split(stripANSI(m.View()), "\n")
	return lines[len(lines)-1]
}

var footerChips = []string{"mic", "audio on", "Workers: idle", "think"}

func assertFooterChips(t *testing.T, m conversationModel, footer string) {
	t.Helper()
	for _, chip := range append(footerChips, m.talkHint()) {
		if !strings.Contains(footer, chip) {
			t.Fatalf("footer lacks chip %q:\n%q", chip, footer)
		}
	}
}

func TestFooterKeepsChipsAndShortcutsInEveryMode(t *testing.T) {
	type mode struct {
		vim     bool
		mode    vimInputMode
		editing string
		compact string
		minimal string
	}
	modes := map[string]mode{
		"non-vim": {editing: "enter send  ^J newline", compact: "·  ^L listen", minimal: "^L  ^O  ^T  ^K"},
		"INSERT":  {vim: true, mode: vimInsert, editing: "esc normal  enter send  ^J newline  tab complete", compact: "esc normal  enter send", minimal: "esc normal  ^L  ^O"},
		"NORMAL":  {vim: true, mode: vimNormal, editing: "i/a insert  0/$/w/b move", compact: "i/a insert  hjkl move", minimal: "i insert  ^L  ^O"},
		"VISUAL":  {vim: true, mode: vimVisual, editing: "hjkl move  y yank  d delete  c change", compact: "hjkl move  y yank", minimal: "esc normal  ^L  ^O"},
	}
	for name, tc := range modes {
		t.Run(name, func(t *testing.T) {
			at := func(width int) (conversationModel, string) {
				m := footerConversation(t, width)
				m.vim.enabled, m.vim.mode = tc.vim, tc.mode
				return m, footerLine(m)
			}

			m, full := at(240)
			assertFooterChips(t, m, full)
			for _, want := range []string{tc.editing, "^L listen  ^O audio  ^T switch  ^K think", "wheel/PgUp/PgDn scroll"} {
				if !strings.Contains(full, want) {
					t.Fatalf("full footer lacks %q:\n%q", want, full)
				}
			}
			if strings.Index(full, "think") > strings.Index(full, "^L listen") {
				t.Fatalf("help sits before the chips:\n%q", full)
			}
			if got := strings.Contains(full, "^R rec"); got == tc.vim {
				t.Fatalf("^R rec shown=%v with vim=%v (Ctrl+R is redo in vim):\n%q", got, tc.vim, full)
			}

			// The chips' width depends on the platform's talk-key label, so the
			// compact width is measured rather than fixed.
			fullHelp, compactHelp, _ := m.footerHelpTiers()
			left := lipgloss.Width(strings.TrimRight(full[:strings.LastIndex(full, fullHelp)], " "))
			width := max(60, left+2+lipgloss.Width(compactHelp))
			if width >= left+lipgloss.Width(fullHelp)+4 {
				t.Fatalf("compact width %d would fit the full help", width)
			}
			m, compact := at(width)
			assertFooterChips(t, m, compact)
			if strings.Contains(compact, "wheel/PgUp/PgDn") || !strings.Contains(compact, tc.compact) {
				t.Fatalf("%d-column footer is not the compact tier (want %q):\n%q", width, tc.compact, compact)
			}

			_, _, minimal := m.footerHelpTiers()
			if !strings.HasPrefix(minimal, tc.minimal) {
				t.Fatalf("minimal help = %q, want prefix %q", minimal, tc.minimal)
			}
			_, narrow := at(59)
			if !strings.Contains(narrow, "mic") || lipgloss.Width(narrow) > 59 {
				t.Fatalf("59-column footer (%d wide):\n%q", lipgloss.Width(narrow), narrow)
			}
		})
	}
}

// Narrowing the terminal cuts help text from the right, never a status chip.
func TestFooterTruncatesHelpBeforeChips(t *testing.T) {
	for _, vim := range []bool{false, true} {
		m := footerConversation(t, 100)
		m.vim.enabled = vim
		footer := footerLine(m)
		assertFooterChips(t, m, footer)
		if !strings.HasSuffix(footer, "…") {
			t.Fatalf("vim=%v: expected the help to be cut at 100 columns:\n%q", vim, footer)
		}
		if lipgloss.Width(footer) > 100 {
			t.Fatalf("vim=%v: footer is %d wide", vim, lipgloss.Width(footer))
		}
	}
}

func TestFooterNonVimStringsUnchanged(t *testing.T) {
	m := newConversation("Samantha")
	full, compact, minimal := m.footerHelpTiers()
	if full != "enter send  ^J newline  ^L listen  ^O audio  ^T switch  ^K think  ^R rec  wheel/PgUp/PgDn scroll" ||
		compact != "·  ^L listen  ^O audio  ^T switch  ^K think  ^R rec" || minimal != "^L  ^O  ^T  ^K" {
		t.Fatalf("non-vim help changed: %q / %q / %q", full, compact, minimal)
	}
}

func TestVimInputLabelsNameModeAndHowToStop(t *testing.T) {
	cases := []struct {
		name    string
		mode    vimInputMode
		pending bool
		want    string
	}{
		{"INSERT", vimInsert, false, "INSERT  ✦ Responding — send a message to interrupt, esc esc to stop"},
		{"VISUAL", vimVisual, false, "VISUAL  ✦ Responding — send a message to interrupt, esc esc to stop"},
		{"NORMAL", vimNormal, false, "NORMAL  ✦ Responding — send a message to interrupt, esc to stop"},
		{"NORMAL pending", vimNormal, true, "NORMAL  ✦ Responding — send a message to interrupt, esc esc to stop"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, runner, cancels := textTurnRunning(t)
			m.vim.enabled, m.vim.mode = true, tc.mode
			if tc.pending {
				m.vim.pending = vimPending{kind: vimPendingOperator, operator: 'd'}
			}
			if view := stripANSI(m.View()); !strings.Contains(view, tc.want) {
				t.Fatalf("label lacks %q:\n%s", tc.want, view)
			}
			presses := 1
			if strings.Contains(tc.want, "esc esc") {
				presses = 2
			}
			for i := 1; i < presses; i++ {
				m, _ = esc(m)
				assertNotStopped(t, m, turnTextRunning, *cancels)
			}
			m, _ = esc(m)
			assertStoppedWithEsc(t, m, runner, *cancels)
		})
	}
}

func TestVimLabelOffersNoStopWhenIdleOrAListIsOpen(t *testing.T) {
	m := footerConversation(t, 120)
	m.vim.enabled, m.vim.mode = true, vimInsert
	if view := stripANSI(m.View()); strings.Contains(view, "to stop") {
		t.Fatalf("idle label offers a stop:\n%s", view)
	}
	m, _, _ = textTurnRunning(t)
	m.vim.enabled, m.vim.mode = true, vimInsert
	setMentionDraft(&m, "/")
	if view := stripANSI(m.View()); strings.Contains(view, "to stop") {
		t.Fatalf("label offers a stop with the command list open:\n%s", view)
	}
}

func TestVimInputSettingSavesAndRoundTrips(t *testing.T) {
	cfg := &config.Config{BrainProvider: "ollama"}
	m := newSettings(cfg, nil)
	saved := recordSaves(&m)
	m.gotoSection(sectionTools)
	row := toolRowNamed(t, &m, "Vim input")
	if row.key != "tui_vim_enabled" || row.kind != rowToggle || row.value != "OFF" {
		t.Fatalf("row = %+v, want an OFF tui_vim_enabled toggle", row)
	}
	m = pressSettingsKey(m, tea.KeySpace)
	if saved["tui_vim_enabled"] != true || !cfg.TUIVimEnabled {
		t.Fatalf("saved = %v cfg = %v, want true", saved, cfg.TUIVimEnabled)
	}
	if row := toolRowNamed(t, &m, "Vim input"); row.value != "ON" || !strings.Contains(m.message, "next conversation") {
		t.Fatalf("row %q message %q", row.value, m.message)
	}
	m = pressSettingsKey(m, tea.KeySpace)
	if saved["tui_vim_enabled"] != false || cfg.TUIVimEnabled {
		t.Fatalf("second toggle saved = %v cfg = %v, want false", saved, cfg.TUIVimEnabled)
	}
}

func TestVimInputSettingWritesThroughTheRealWriter(t *testing.T) {
	path := realWriterInstall(t, "# keep me\ntui_vim_enabled: false\n")
	cfg := &config.Config{}
	m := newSettings(cfg, nil)
	m.gotoSection(sectionTools)
	toolRowNamed(t, &m, "Vim input")
	m.selectCurrent()
	if strings.Contains(m.message, "Failed to save") {
		t.Fatalf("real writer refused the toggle: %s", m.message)
	}
	loaded, err := config.LoadRaw()
	if err != nil {
		t.Fatalf("LoadRaw: %v", err)
	}
	if !loaded.TUIVimEnabled || !strings.Contains(readWritten(t, path), "tui_vim_enabled: true") {
		t.Fatalf("tui_vim_enabled did not round-trip: loaded=%v", loaded.TUIVimEnabled)
	}
}

func TestNewConversationStartsInVimWhenTheSettingIsOn(t *testing.T) {
	for _, on := range []bool{true, false} {
		app := wiredApp(func(context.Context, BuildProgress, string, string) (*ConversationRuntime, error) {
			return fakeRuntime(), nil
		})
		app.cfg.TUIVimEnabled = on
		app.conversation.vim = vimState{enabled: !on, mode: vimVisual}
		model, _ := app.Update(startPipelineMsg{})
		app = model.(App)
		model, _ = app.Update(runtimeReadyMsg{rt: fakeRuntime()})
		app = model.(App)
		if app.conversation.vim.enabled != on {
			t.Fatalf("setting %v: vim enabled = %v", on, app.conversation.vim.enabled)
		}
		if on && app.conversation.vim.mode != vimNormal || !on && app.conversation.vim.mode != vimInsert {
			t.Fatalf("setting %v: mode = %d", on, app.conversation.vim.mode)
		}
	}
}

// A rebuild of the same session keeps the mode /vim chose for it.
func TestRebuiltSessionKeepsItsVimToggle(t *testing.T) {
	rt := fakeRuntime()
	rt.SessionID = "session-1"
	app := wiredApp(func(context.Context, BuildProgress, string, string) (*ConversationRuntime, error) {
		return rt, nil
	})
	app.cfg.TUIVimEnabled = true
	model, _ := app.Update(startPipelineMsg{})
	app = model.(App)
	model, _ = app.Update(runtimeReadyMsg{rt: rt})
	app = model.(App)
	app.conversation.configureVim([]string{"off"})
	model, _ = app.Update(runtimeReadyMsg{rt: rt})
	app = model.(App)
	if app.conversation.vim.enabled {
		t.Fatal("rebuilding the same session undid its /vim off")
	}
}

func TestVimCommandStillTogglesWithTheDefaultOn(t *testing.T) {
	m, _ := startedConversation(t, &fakeTurnRunner{}, false)
	m.startVim(true)
	m, _ = typeAndEnter(m, "/vim")
	if m.vim.enabled {
		t.Fatal("/vim did not turn vim off")
	}
	m, _ = typeAndEnter(m, "/vim")
	if !m.vim.enabled || m.vim.mode != vimNormal {
		t.Fatalf("/vim did not turn vim back on: enabled=%v mode=%d", m.vim.enabled, m.vim.mode)
	}
}
