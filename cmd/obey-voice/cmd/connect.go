//go:build !integration

package cmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/connect"
	"github.com/Obedience-Corp/obey-voice/internal/connect/window"
	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

var (
	connectLines  bool
	connectCode   string
	connectDevice string
	connectNew    bool
	connectWant   host.StartRequest

	connectSoundScript, connectSoundOut string
)

var connectCmd = &cobra.Command{
	Use:   "connect <computer>",
	Short: "Use Obey Voice on another computer, from this one",
	Long: `Open Obey Voice on another of your computers, in this terminal. It is the app
as it is there: its conversations, personas, settings, workers and files.
You talk to it and hear it at this computer: its microphone and speaker are the
ones used, chosen in Obey Voice's settings here. With --text you type only, and
no microphone is opened.

The app has this under "Connect to another computer".

On the other computer, choose "Use on another device" in the app, or run
"obey-voice host". It shows the command to pair this one with it, once:

  obey-voice connect 192.168.1.20 --code 482913-ABCD-EFGH-JKLM-NPQR

After that its name is enough:

  obey-voice connect desk               New conversation
  obey-voice connect desk --continue    The newest saved conversation
  obey-voice connect desk --resume ID   That saved conversation

Quitting ends the conversation and saves it there. Losing the network does
not: this window reconnects by itself, and if you close it, connecting again
returns to the conversation for the next ten minutes.

"obey-voice computers" lists the computers this one is paired with.

--lines is a different tool: a line-by-line client for "obey-voice serve", for
debugging its protocol. It needs --token. Commands: /interrupt, /clear,
/audio on, /audio off, /quit. It verifies the server's certificate against the
system's roots and --ca-cert; --fingerprint pins it as well.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if connectLines {
			if connectToken == "" {
				return errors.New("--lines needs --token, which obey-voice serve prints")
			}
			return runConnectLines(args[0])
		}
		for _, name := range []string{"token", "ca-cert", "fingerprint", "audio-out"} {
			if cmd.Flags().Changed(name) {
				return fmt.Errorf("--%s goes with --lines, the debugging client for obey-voice serve", name)
			}
		}
		if !stdinIsTerminal() {
			return errors.New("connect opens a window, and this is not a terminal")
		}
		ctx, cancel := signalContext()
		defer cancel()
		return runConnect(ctx, cmd.OutOrStdout(), args[0])
	},
}

func init() {
	flags := connectCmd.Flags()
	flags.StringVar(&connectCode, "code", "", "Pair with the computer, using the code it printed")
	flags.StringVar(&connectDevice, "name", "", "With --code: what to call this device there (default: this computer's name)")
	flags.StringVar(&connectWant.Resume, "resume", "", "Open the saved conversation with this ID")
	flags.BoolVar(&connectWant.Continue, "continue", false, "Open the newest saved conversation")
	flags.StringVar(&connectWant.WorkDir, "work-dir", "", "Folder on the other computer for the conversation to work in")
	flags.StringVar(&connectWant.Persona, "persona", "", "Start with this persona")
	flags.BoolVar(&connectWant.Text, "text", false, "Type only: use neither the microphone nor the speaker")
	flags.StringVar(&connectSoundScript, "sound-script", "", "For tests and demos: a script of WAV files to hear in place of the microphone")
	flags.StringVar(&connectSoundOut, "sound-out", "", "With --sound-script: folder for what was heard and played")
	_ = flags.MarkHidden("sound-script")
	_ = flags.MarkHidden("sound-out")
	connectCmd.MarkFlagsRequiredTogether("sound-script", "sound-out")
	flags.BoolVar(&connectNew, "new", false, "Start a new conversation even if one is waiting for this device")
	flags.BoolVar(&connectLines, "lines", false, "Debug obey-voice serve line by line, with --token")
	flags.StringVar(&connectCACert, "ca-cert", "", "With --lines: PEM CA or server certificate to trust in addition to system roots")
	flags.StringVar(&connectToken, "token", "", "With --lines: bearer token issued by obey-voice serve")
	flags.StringVar(&connectFingerprint, "fingerprint", "", "With --lines: pin the server's certificate SHA-256 (hex)")
	flags.StringVar(&connectAudioOut, "audio-out", "", "With --lines: append raw pcm_s16le audio_chunk payloads to this file")
	connectCmd.MarkFlagsMutuallyExclusive("resume", "continue", "new")
	connectCmd.MarkFlagsMutuallyExclusive("resume", "work-dir")
	connectCmd.MarkFlagsMutuallyExclusive("resume", "persona")
	connectCmd.MarkFlagsMutuallyExclusive("continue", "work-dir")
	connectCmd.MarkFlagsMutuallyExclusive("continue", "persona")
	rootCmd.AddCommand(connectCmd)
}

func runConnect(ctx context.Context, out io.Writer, who string) error {
	computers := connect.New(config.ConfigDir())
	program := config.CurrentProduct().Command
	var to connect.Computer
	var err error
	if connectCode != "" {
		if to, err = computers.Pair(ctx, who, connectCode, cmp.Or(connectDevice, computers.DeviceName())); err != nil {
			return fmt.Errorf("pair with %s: %w", who, err)
		}
		fmt.Fprintf(out, "Paired with %[1]s. From now on: %[2]s connect %[1]s\n", to.Name, program)
	} else if to, err = computers.Find(who); err != nil {
		return withCommand(err, program)
	}
	conversation, err := openThere(ctx, out, computers, to)
	if err != nil {
		return withCommand(err, program)
	}

	var sound window.Sound
	if !connectWant.Text {
		if sound, err = ConnectSound(connectSoundScript, connectSoundOut); err != nil {
			return fmt.Errorf("%w. With --text you can type without sound", err)
		}
	}
	closed, err := window.Run(ctx, conversation, sound)
	if err != nil {
		return withCommand(err, program)
	}
	switch {
	case closed.How == agentlink.Left:
		fmt.Fprintf(out, "The conversation is still open on %[1]s, and waits ten minutes for you. `%[2]s connect %[1]s` returns to it.\n", to.Name, program)
	case closed.Why != "" && closed.Saved != "":
		return fmt.Errorf("%s. It is saved: `%s connect %s --resume %s` goes on with it", closed.Why, program, to.Name, closed.Saved)
	case closed.Why != "":
		return errors.New(closed.Why)
	case closed.Saved != "":
		fmt.Fprintf(out, "Saved on %[1]s. To go on with it: %[2]s connect %[1]s --resume %[3]s\n", to.Name, program, closed.Saved)
	}
	return nil
}

// openThere has the other computer open the conversation asked for. Just after
// pairing it waits for the person to allow this device, which they do there.
func openThere(ctx context.Context, out io.Writer, computers *connect.Computers, to connect.Computer) (*connect.Conversation, error) {
	opened, err := openConversation(ctx, out, computers, to)
	why, ok := errors.AsType[*connect.Error](err)
	if connectCode == "" || !ok || why.Kind != connect.NotAllowed {
		return opened, err
	}
	fmt.Fprintf(out, "\n%s has to allow this device first. Run this there:\n\n  %s\n\nIt can then do anything you can do at that computer, commands included.\nWaiting. Ctrl+C stops waiting.\n", to.Name, why.Command)
	if err := computers.WaitAllowed(ctx, to.ID); err != nil {
		return nil, err
	}
	return openConversation(ctx, out, computers, to)
}

func openConversation(ctx context.Context, out io.Writer, computers *connect.Computers, to connect.Computer) (*connect.Conversation, error) {
	if !connectNew && connectWant == (host.StartRequest{Text: connectWant.Text}) {
		there, err := computers.Look(ctx, to.ID)
		if err != nil {
			return nil, err
		}
		if left, ok := there.Left(!connectWant.Text); ok {
			fmt.Fprintf(out, "Returning to the conversation this device left open on %s. --new starts another.\n", to.Name)
			return computers.Return(ctx, to.ID, left.ID)
		}
	}
	return computers.Start(ctx, to.ID, connectWant)
}

// withCommand adds what to type to a reason another computer gave.
func withCommand(err error, program string) error {
	why, ok := errors.AsType[*connect.Error](err)
	if !ok {
		return err
	}
	switch why.Kind {
	case connect.Unknown:
		return fmt.Errorf("%w. Run `%s host` there and copy the command it prints", err, program)
	case connect.NotAllowed:
		return fmt.Errorf("%w. To allow it, run `%s` there", err, why.Command)
	case connect.Unpaired:
		return fmt.Errorf("%w: run `%s host` there and copy the command it prints", err, program)
	case connect.Disconnected:
		return fmt.Errorf("%w: `%s connect %s`", err, program, why.Computer)
	case connect.Ended:
		return fmt.Errorf("%w: `%s connect %s --continue` opens it", err, program, why.Computer)
	}
	return err
}
