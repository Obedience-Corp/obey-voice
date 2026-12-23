package tui

import (
	"context"
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
)

// launcherHost is the start menu watching whether other devices can connect.
type launcherHost struct {
	updates <-chan hostctl.Update
	stop    context.CancelFunc
}

type launcherHostMsg struct {
	from  *launcherHost
	state string
	ok    bool
}

func (w *launcherHost) next() tea.Cmd {
	return func() tea.Msg {
		update, ok := <-w.updates
		if update.Err != nil {
			return launcherHostMsg{w, "", ok}
		}
		return launcherHostMsg{w, update.Status.InUse(), ok}
	}
}

// syncLauncherHost watches while the start menu is the screen, whichever way
// it was come to, and no longer.
func (a *App) syncLauncherHost() tea.Cmd {
	visible := !a.quitting && a.screen == screenLauncher && a.devices != nil && a.devices.Host != nil
	switch {
	case visible && a.hosting == nil:
		ctx := a.runCtx
		if ctx == nil {
			ctx = context.Background()
		}
		ctx, stop := context.WithCancel(ctx)
		a.hosting = &launcherHost{a.devices.Host.Watch(ctx), stop}
		return a.hosting.next()
	case !visible && a.hosting != nil:
		a.hosting.stop()
		a.hosting = nil
	}
	return nil
}

func (a *App) onLauncherHost(msg launcherHostMsg) tea.Cmd {
	if msg.from != a.hosting || !msg.ok {
		return nil
	}
	a.launcher = a.launcher.withHostState(msg.state)
	return a.hosting.next()
}

func (m launcherModel) withHostState(state string) launcherModel {
	m.hostState = state
	m.items = slices.Clone(m.items)
	for i := range m.items {
		if m.items[i].action == actionRemote {
			m.items[i].state = state
		}
	}
	return m
}

func (i launcherItem) stated() string {
	if i.state == "" {
		return i.label
	}
	return i.label + " · " + i.state
}
