//go:build !integration

package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/host"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/session"
)

// newHostConversationCmd is one conversation of `host`: the terminal app with
// its window on another device. The host starts it, and nobody types it.
func newHostConversationCmd() *cobra.Command {
	var spec host.Spec
	var idle time.Duration
	cmd := &cobra.Command{
		Use: "conversation", Hidden: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := signalContext()
			defer cancel()
			if err := runHostConversation(ctx, spec, idle, os.Stdin); err != nil {
				// The host shows the last line of this to the device, so it is
				// not dressed up for a terminal.
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return nil
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&spec.ID, "id", "", "")
	flags.StringVar(&spec.Socket, "socket", "", "")
	flags.StringVar(&spec.Device.ID, "device", "", "")
	flags.StringVar(&spec.Device.Name, "device-name", "", "")
	flags.StringVar(&spec.Session, "resume", "", "")
	flags.StringVar(&spec.WorkDir, "work-dir", "", "")
	flags.StringVar(&spec.Persona, "persona", "", "")
	flags.BoolVar(&spec.Text, "text", false, "")
	flags.DurationVar(&idle, "idle", hostIdle, "")
	return cmd
}

var (
	errHostStopped = errors.New("the host was stopped")
	errLeftAlone   = errors.New("nobody came back")
)

// runHostConversation is the conversation until the person quits it, the host
// goes (lifeline ends), or nobody has had a window on it for idle and nothing
// is running.
func runHostConversation(ctx context.Context, spec host.Spec, idle time.Duration, lifeline io.Reader) error {
	audio.TurnDevicesOff("the microphone and speaker of the computer the conversation runs on are not used from another device")
	textMode, noVoice, personaOverride = spec.Text, spec.Text, spec.Persona
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		_, _ = io.Copy(io.Discard, lifeline)
		cancel(errHostStopped)
	}()

	chat := &appTUI.Agent{}
	var sound agentlink.Sound
	var silent func() bool
	if !spec.Text {
		seat := takeConnectedSound()
		defer seat.Close()
		sound, silent = seat, func() bool { return !seat.State().Held }
	}
	server, err := agentlink.ListenAt(ctx, spec.Socket, config.CurrentProduct().Name, chat, sound)
	if err != nil {
		return err
	}
	defer server.Close()
	conversationMeetings = server.CanRecord
	chat.State, chat.Frame, chat.Raw = server.State, server.Frame, server.Raw
	chat.Elsewhere = &appTUI.Elsewhere{Copy: server.Copy, Bell: server.Bell, Record: server.Record, TypingOnly: spec.Text, Silent: silent}

	err = runHostChat(ctx, spec, chat, idle, server.Clients, cancel)
	ended := agentlink.Ended{}
	if saved, loadErr := session.Load(cmp.Or(chat.Session(), spec.Session)); loadErr == nil && len(saved.Turns) > 0 {
		ended.Saved = saved.ID
	}
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, errLeftAlone):
		ended.Why = "The conversation ended because nobody came back to it"
	case cause != nil:
		ended.Why = "The conversation ended because that computer stopped letting devices connect"
	case err != nil:
		ended.Why = "The conversation could not go on: " + err.Error()
	}
	server.End(ended)
	if err != nil && cause == nil {
		// It can fail before the device's window has opened.
		for deadline := time.Now().Add(30 * time.Second); !server.Told() && ctx.Err() == nil && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
		}
	}
	return err
}

func runHostChat(ctx context.Context, spec host.Spec, chat *appTUI.Agent, idle time.Duration, windows func() int, end context.CancelCauseFunc) error {
	cfg, err := loadConversationSettings()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if spec.WorkDir != "" {
		info, err := config.ResolveWorkDirInfo(cfg, spec.WorkDir)
		if err != nil {
			return err
		}
		resolvedWorkDir, resolvedWorkDirSource = info.Dir, string(info.Source)
	}
	stampWorkDir(cfg)
	if err := enterWorkDir(cfg.WorkDir); err != nil {
		return err
	}
	go endWhenLeftAlone(ctx, chat, idle, windows, end)
	build := withConnectedSound(conversationRuntimeBuilderWithDirectory(nil, spec.Text, spec.Text, spec.WorkDir))
	return chat.Run(ctx, cfg, claiming(hostClaims(), host.Holder{Conversation: spec.ID, Device: spec.Device}, spec.Session, build))
}

func endWhenLeftAlone(ctx context.Context, chat *appTUI.Agent, idle time.Duration, windows func() int, end context.CancelCauseFunc) {
	seen := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(min(idle/4, 5*time.Second)):
		}
		if windows() > 0 {
			seen = time.Now()
			continue
		}
		if time.Since(seen) < idle {
			continue
		}
		asking, cancel := context.WithTimeout(ctx, 5*time.Second)
		working := chat.Working(asking)
		cancel()
		if !working {
			end(errLeftAlone)
			return
		}
	}
}

// claiming holds each saved conversation the builder opens for as long as it
// is open, and refuses one that another process of the host has. The first
// conversation built is the session named, if one is.
func claiming(claims host.Claims, by host.Holder, first string, build appTUI.RuntimeBuilder) appTUI.RuntimeBuilder {
	return func(ctx context.Context, progress appTUI.BuildProgress, sessionID, personaID string) (*appTUI.ConversationRuntime, error) {
		if sessionID == "" {
			sessionID = first
		}
		first = ""
		var claim *host.Claim
		if sessionID != "" {
			var err error
			if claim, err = claims.Take(sessionID, by); err != nil {
				if held, ok := errors.AsType[*host.HeldError](err); ok {
					return nil, &appTUI.SessionOpenError{Where: held.Holder.Device.Name}
				}
				return nil, err
			}
		}
		rt, err := build(ctx, progress, sessionID, personaID)
		if err != nil {
			claim.Release()
			return nil, err
		}
		if claim == nil {
			if claim, err = claims.Take(rt.SessionID, by); err != nil {
				rt.Cleanup()
				return nil, err
			}
		}
		cleanup := rt.Cleanup
		rt.Cleanup = func() {
			cleanup()
			claim.Release()
		}
		return rt, nil
	}
}
