//go:build !integration

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/presence"
	"github.com/Obedience-Corp/obey-voice/internal/service"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/session"
)

// A product's assistant is one long-lived agent: the chat, run with no
// terminal of its own (internal/tui.Agent), on a local socket
// (internal/agentlink). `background run` is that agent, whether a service
// started it at login or the chat command did because none was running. The
// chat command opens a window on it; closing the window leaves it listening
// for its name. There is one conversation, one microphone and one set of
// jobs, whatever is or is not looking at them.

// runAgent is the agent until ctx ends or it is told to stop, kept up
// through a conversation that cannot be built.
func runAgent(ctx context.Context, out io.Writer) error {
	running := config.CurrentProduct()
	chat := &appTUI.Agent{}
	server, err := agentlink.Listen(ctx, running.Slug, running.Name, chat)
	if errors.Is(err, agentlink.ErrTaken) {
		return fmt.Errorf("%s is already running", running.Name)
	}
	if err != nil {
		return err
	}
	// Outside the tries below: a window open while the model is missing
	// stays open, and is drawn on again when there is a conversation.
	defer server.Close()
	chat.State, chat.Frame, chat.Raw, chat.Left = server.State, server.Frame, server.Raw, server.Left

	var notify presence.Notifier
	if cfg, err := config.Load(); err == nil && cfg.BackgroundNotifications {
		notify = presence.Desktop(running.Name)
	}
	fmt.Fprintf(out, "  %s is running. `%s` opens a window.\n", running.Name, running.Command)
	return runBackground(ctx, func() error {
		// Read again on every try: fixing a setting is one way out of not
		// being able to start.
		cfg, err := loadConversationSettings()
		if err != nil {
			return fmt.Errorf("load config: %w", err)
		}
		stampWorkDir(cfg)
		if err := enterWorkDir(cfg.WorkDir); err != nil {
			return err
		}
		err = chat.Run(ctx, cfg, followedByPresence(continuing(lastConversation(cfg), conversationRuntimeBuilder)))
		var failed *appTUI.BuildError
		if errors.As(err, &failed) && ctx.Err() == nil {
			// A window open now, or opened while waiting to try again,
			// has no chat to show: tell it why.
			server.Unavailable(failed.Err.Error())
			return &startError{failed.Err}
		}
		return err
	}, notify, out)
}

// lastConversation is the conversation the agent picks up when it starts:
// the one it was last in, so that restarting it, or the machine, is not a
// reason to begin again. Nil when there is none yet.
//
// A conversation is saved with the folder it was started in, and one opened
// by hand goes back there. The agent's own carries on wherever the agent
// works now: those saved folders came from how an earlier run was started,
// and following them would leave the work_dir setting dead after the first
// conversation. A folder chosen for a persona is a choice, and is kept.
func lastConversation(cfg *config.Config) *session.Session {
	last := session.Latest()
	if last == nil {
		return nil
	}
	now := config.WorkDirInfoFrom(cfg)
	here := config.ConversationDirectory{Dir: now.Dir, Source: string(now.Source)}
	kept := make(map[string]config.ConversationDirectory)
	if last.Directories != nil {
		for id, dir := range last.Directories.Personas {
			if dir.Source == "persona" || dir.Source == "session" {
				kept[id] = dir
			}
		}
	}
	last.Directories = &config.ConversationDirectories{Default: here, Personas: kept}
	last.WorkDir, last.WorkDirSource = here.Dir, here.Source
	return last
}

// continuing builds the agent's first conversation from last, and every
// later one as the window asks. A saved conversation that can no longer be
// opened must not keep the agent down, so that one failure starts a new
// conversation instead. Anything else that fails, a model that is not there
// yet, is tried again with the same conversation.
func continuing(last *session.Session, builder func(*session.Session) appTUI.RuntimeBuilder) appTUI.RuntimeBuilder {
	build := builder(last)
	return func(ctx context.Context, progress appTUI.BuildProgress, sessionID, personaID string) (*appTUI.ConversationRuntime, error) {
		picked := last
		last = nil
		rt, err := build(ctx, progress, sessionID, personaID)
		var unusable *appTUI.PersonaBindingError
		if err == nil || picked == nil || !errors.As(err, &unusable) || unusable.SessionID != picked.ID || ctx.Err() != nil {
			return rt, err
		}
		if sessionID != "" && sessionID != picked.ID {
			return rt, err
		}
		log.Printf("obey-voice: agent: conversation %s cannot be continued, starting a new one: %v", picked.ID, err)
		return builder(nil)(ctx, progress, "", personaID)
	}
}

// followedByPresence has `background status` and the desktop follow each
// conversation the agent builds: it builds another whenever the session or
// the model changes.
func followedByPresence(build appTUI.RuntimeBuilder) appTUI.RuntimeBuilder {
	return func(ctx context.Context, progress appTUI.BuildProgress, sessionID, personaID string) (*appTUI.ConversationRuntime, error) {
		rt, err := build(ctx, progress, sessionID, personaID)
		if err != nil || rt == nil || rt.Bus == nil {
			return rt, err
		}
		stop := backgroundPresence.Follow(rt.Bus)
		backgroundPresence.Set(presence.Listening)
		cleanup := rt.Cleanup
		rt.Cleanup = func() {
			stop()
			if cleanup != nil {
				cleanup()
			}
		}
		return rt, nil
	}
}

// agentStartWait is how long the chat command waits for an agent it started
// to answer. The agent answers before it loads a model; the window shows the
// loading.
var agentStartWait = 15 * time.Second

// openWindowOnAgent puts this terminal on the product's agent, starting the
// agent first when none is running. opened is false when this is Obey Voice,
// or a system with no agent socket yet, and the chat opens its own
// conversation as it always has.
//
// An assistant that is not waiting for its name (named is false) is not started
// either. It answers whatever it hears, so one left running after its window
// closed would go on answering the room.
func openWindowOnAgent(ctx context.Context, named bool, out io.Writer) (opened bool, err error) {
	running := config.CurrentProduct()
	if config.IsObeyVoice() || !agentlink.Supported() {
		return false, nil
	}
	if !agentlink.Running(running.Slug) {
		if !named {
			return false, nil
		}
		if err := startAgent(ctx); err != nil {
			return true, fmt.Errorf("start %s: %w", running.Name, err)
		}
		// Said once, where it happens: someone who only ever opened a chat
		// now has an assistant that listens after the window closes.
		fmt.Fprintf(out, "%s was not running, and has been started. It keeps listening for its name after this window closes; `%s background stop` stops it.\n", running.Name, running.Command)
	}
	ended, err := agentlink.Attach(ctx, running.Slug)
	switch {
	case err != nil:
		return true, err
	case ended == agentlink.Gone:
		fmt.Fprintf(out, "%s stopped.\n", running.Name)
	default:
		fmt.Fprintf(out, "%s is still listening for its name. `%s background stop` stops it.\n", running.Name, running.Command)
	}
	return true, nil
}

// startAgent starts the product's agent and waits for it to answer: the
// installed service where there is one, so that it is the service's from
// then on, and otherwise this program again, detached from this terminal.
func startAgent(ctx context.Context) error {
	running := config.CurrentProduct()
	svc, err := backgroundService()
	if err != nil {
		return err
	}
	if state, statusErr := svc.Status(ctx); statusErr == nil && state.Installed {
		if err := svc.Start(ctx); err != nil {
			return err
		}
	} else if err := spawnAgent(svc); err != nil {
		return err
	}
	deadline := time.Now().Add(agentStartWait)
	for !agentlink.Running(running.Slug) {
		if time.Now().After(deadline) {
			return fmt.Errorf("it did not come up in %s. %s has what it printed", agentStartWait, agentLogPath())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

// agentLogPath is where an agent started by the chat command prints. One
// started by the service prints to the service's log.
func agentLogPath() string {
	return filepath.Join(config.ConfigDir(), "background.log")
}

// spawnAgent runs `background run` as its own session, so closing the
// terminal that started it does not end it.
func spawnAgent(svc *service.Service) error {
	path := agentLogPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	agent := exec.Command(svc.Executable, svc.Args...)
	agent.Stdin, agent.Stdout, agent.Stderr = nil, log, log
	service.Detach(agent)
	if err := agent.Start(); err != nil {
		return err
	}
	return agent.Process.Release()
}

// stopAgent ends a running agent that no service owns. stopped is false when
// none was running.
func stopAgent(ctx context.Context) (stopped bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err = agentlink.Stop(ctx, config.CurrentProduct().Slug)
	if errors.Is(err, agentlink.ErrNoAgent) || errors.Is(err, agentlink.ErrUnsupported) {
		return false, nil
	}
	return err == nil, err
}

// clearAgent asks a running agent to forget its conversation so far. asked
// is false when there is none to ask.
func clearAgent(ctx context.Context) (asked bool, err error) {
	err = agentlink.Clear(ctx, config.CurrentProduct().Slug)
	if errors.Is(err, agentlink.ErrNoAgent) || errors.Is(err, agentlink.ErrUnsupported) {
		return false, nil
	}
	return err == nil, err
}

// refuseBesideAgent keeps a second conversation, with its own microphone,
// from starting next to the agent: one resumed by name, one with no terminal.
func refuseBesideAgent() error {
	running := config.CurrentProduct()
	if config.IsObeyVoice() || !agentlink.Running(running.Slug) {
		return nil
	}
	return fmt.Errorf("%[1]s is already running. `%[2]s` opens a window on it, and /sessions there changes conversation", running.Name, running.Command)
}
