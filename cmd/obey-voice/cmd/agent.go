//go:build !integration

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/presence"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// A product's assistant as one long-lived agent: the chat run with no
// terminal, which the product's chat command attaches a window to. It is not
// what the background service runs yet. Asleep, the service recognises
// nothing and only listens for the name; the chat still recognises
// everything it hears and decides afterwards, and until it can sleep the
// same way the agent is started by hand, for trying it.

// newAgentCmd is `background agent`.
func newAgentCmd() *cobra.Command {
	var typed, silent bool
	agent := &cobra.Command{
		Use:    "agent",
		Short:  "Be the assistant as one agent that the chat attaches to (not ready for daily use)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			skipTUI, textMode, noVoice, runningAsBackground = true, typed, silent, true
			absPathFlag(&transcriptLogPath)
			ctx, cancel := signalContext()
			defer cancel()
			return runAgent(ctx, cmd.OutOrStdout())
		},
	}
	agent.Flags().BoolVar(&typed, "text", false, "typed input only: do not open the microphone")
	agent.Flags().BoolVar(&silent, "no-voice", false, "do not speak replies")
	return agent
}

// errBackgroundRunning is the windowless background conversation being up
// when an agent is asked for: two of one assistant, each with a microphone.
var errBackgroundRunning = errors.New("the background service is already running")

func runAgent(ctx context.Context, out io.Writer) error {
	running := config.CurrentProduct()
	chat := &appTUI.Agent{}
	server, err := agentlink.Listen(ctx, running.Slug, running.Name, chat)
	if errors.Is(err, agentlink.ErrTaken) {
		return fmt.Errorf("%s is already running as an agent", running.Name)
	}
	if err != nil {
		return err
	}
	// After the socket is this one's: what is left to be running is the
	// windowless background conversation, which an agent says nothing to.
	if _, live := backgroundDoing(running.Slug); live {
		server.Close()
		return fmt.Errorf("%w. `%s background stop` first", errBackgroundRunning, running.Command)
	}
	// Outside the tries below: a window open while the model is missing
	// stays open, and is drawn on again when there is a conversation.
	defer server.Close()
	chat.State, chat.Frame, chat.Left = server.State, server.Frame, server.Left

	var notify presence.Notifier
	if cfg, err := config.Load(); err == nil && cfg.BackgroundNotifications {
		notify = presence.Desktop(running.Name)
	}
	fmt.Fprintf(out, "  %s is running as an agent. `%s` opens a window on it.\n", running.Name, running.Command)
	return runBackground(func() error {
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
		err = chat.Run(ctx, cfg, followedByPresence(conversationRuntimeBuilder(nil)))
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

// attachToAgent puts this terminal on the product's agent, if one is
// running. attached is false when none is, and the chat opens its own
// conversation as it always has.
func attachToAgent(ctx context.Context, out io.Writer) (attached bool, err error) {
	running := config.CurrentProduct()
	if config.IsObeyVoice() || !agentlink.Running(running.Slug) {
		return false, nil
	}
	ended, err := agentlink.Attach(ctx, running.Slug)
	switch {
	case errors.Is(err, agentlink.ErrNoAgent):
		return false, nil
	case err != nil:
		return true, err
	case ended == agentlink.Gone:
		fmt.Fprintf(out, "%s stopped.\n", running.Name)
	default:
		fmt.Fprintf(out, "%s is still running.\n", running.Name)
	}
	return true, nil
}

// refuseBesideAgent keeps a second conversation, with its own microphone,
// from starting next to an agent: the windowless background conversation,
// one resumed by name, one with no terminal.
func refuseBesideAgent() error {
	running := config.CurrentProduct()
	if config.IsObeyVoice() || !agentlink.Running(running.Slug) {
		return nil
	}
	return fmt.Errorf("%[1]s is already running. `%[2]s` opens a window on it, and /sessions there changes conversation", running.Name, running.Command)
}
