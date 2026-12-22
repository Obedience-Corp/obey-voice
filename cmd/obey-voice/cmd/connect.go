//go:build !integration

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

var (
	connectLines  bool
	connectCode   string
	connectDevice string
	connectNew    bool
	connectWant   host.StartRequest
)

var connectCmd = &cobra.Command{
	Use:   "connect <computer>",
	Short: "Use Obey Voice on another computer, from this one",
	Long: `Open Obey Voice on another of your computers, in this terminal. It is the app
as it is there: its conversations, personas, settings, workers and files.
You talk to it and hear it at this computer: its microphone and speaker are the
ones used, chosen in Obey Voice's settings here. With --text you type only, and
no microphone is opened.

On the other computer, run "obey-voice host". It prints the command to pair
this one with it, once:

  obey-voice connect 192.168.1.20 --code 482913-ABCD-EFGH-JKLM-NPQR

After that its name is enough:

  obey-voice connect desk               New conversation
  obey-voice connect desk --continue    The newest saved conversation
  obey-voice connect desk --resume ID   That saved conversation

Quitting ends the conversation and saves it there. Losing the network does
not: this window reconnects by itself, and if you close it, connecting again
returns to the conversation for the next ten minutes.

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

func knownHosts() host.KnownHosts {
	return host.KnownHosts{Dir: filepath.Join(config.ConfigDir(), "connect")}
}

// computerName is what this computer is called, without its network's part.
func computerName() string {
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	if name == "" {
		name = "computer"
	}
	return name
}

func runConnect(ctx context.Context, out io.Writer, who string) error {
	known := knownHosts()
	program := config.CurrentProduct().Command
	var to host.Known
	var err error
	if connectCode != "" {
		name := connectDevice
		if name == "" {
			name = computerName()
		}
		if to, err = host.Pair(ctx, who, connectCode, name); err != nil {
			return fmt.Errorf("pair with %s: %w", who, err)
		}
		if err := known.Save(to); err != nil {
			return err
		}
		fmt.Fprintf(out, "Paired with %[1]s. From now on: %[2]s connect %[1]s\n", to.Name, program)
	} else if to, err = known.Find(who); errors.Is(err, host.ErrUnknownHost) {
		return fmt.Errorf("this device is not paired with %s. Run `%s host` there and copy the command it prints", who, program)
	} else if err != nil {
		return err
	}

	client, err := host.NewClient(to)
	if err != nil {
		return err
	}
	id, err := openThere(ctx, out, client, to)
	if err != nil && !isRefusal(err) && ctx.Err() == nil {
		// Computers change address. One that answers with the same
		// certificate is the same computer.
		if address, _ := netapi.FindHost(ctx, to.Fingerprint(), 3*time.Second); address != "" && address != to.Address {
			moved := to
			moved.Address = address
			if client, err = host.NewClient(moved); err != nil {
				return err
			}
			if id, err = openThere(ctx, out, client, to); err == nil {
				if to, err = known.Move(to, address); err != nil {
					fmt.Fprintf(out, "Could not remember the new address of %s: %v\n", to.Name, err)
				}
				err = nil
			}
		}
	}
	if err != nil {
		return explain(err, to, program)
	}

	dial := func(ctx context.Context) (*agentlink.Conn, error) {
		link, err := client.Link(ctx, id)
		if err == nil {
			var conn *agentlink.Conn
			if conn, err = agentlink.Open(ctx, link); err == nil {
				return conn, nil
			}
		}
		if final := explain(err, to, program); final != err {
			return nil, &agentlink.Final{Err: final}
		}
		return nil, err
	}
	stopSound := func() {}
	if !connectWant.Text {
		if stopSound, err = useThisSound(ctx, dial); err != nil {
			return fmt.Errorf("%w. With --text you can type without sound", err)
		}
	}
	closed, err := agentlink.Window{Elsewhere: to.Name, Dial: dial}.Run(ctx)
	stopSound()
	if err != nil {
		return err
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

// grantEvery is how often a device that has just paired asks whether it has
// been let in.
const grantEvery = 2 * time.Second

// openThere has the host open the conversation asked for. Just after pairing
// it waits for the person to allow this device, which they do at the host.
func openThere(ctx context.Context, out io.Writer, client *host.Client, to host.Known) (string, error) {
	id, err := openConversation(ctx, out, client, to)
	var refusal *host.Refusal
	if connectCode == "" || !errors.As(err, &refusal) || refusal.Code != host.CodeNotGranted {
		return id, err
	}
	fmt.Fprintf(out, "\n%s has to allow this device first. Run this there:\n\n  %s\n\nIt can then do anything you can do at that computer, commands included.\nWaiting. Ctrl+C stops waiting.\n", to.Name, refusal.Command)
	for {
		select {
		case <-ctx.Done():
			return "", err
		case <-time.After(grantEvery):
		}
		id, err := openConversation(ctx, out, client, to)
		if refusal = nil; !errors.As(err, &refusal) || refusal.Code != host.CodeNotGranted {
			return id, err
		}
	}
}

func openConversation(ctx context.Context, out io.Writer, client *host.Client, to host.Known) (string, error) {
	want := connectWant
	if !connectNew && want == (host.StartRequest{Text: want.Text}) {
		running, err := client.Conversations(ctx)
		if err != nil {
			return "", err
		}
		for i := len(running) - 1; i >= 0; i-- {
			// One that is typed only has no sound to give this window.
			if running[i].Yours && running[i].Links == 0 && (want.Text || !running[i].Text) {
				fmt.Fprintf(out, "Returning to the conversation this device left open on %s. --new starts another.\n", to.Name)
				return running[i].ID, nil
			}
		}
	}
	return client.Start(ctx, want)
}

func isRefusal(err error) bool {
	_, ok := errors.AsType[*host.Refusal](err)
	return ok
}

// explain is an error that trying again will not change, told in terms of what
// to do about it. Any other comes back as it was.
func explain(err error, to host.Known, program string) error {
	if refusal, ok := errors.AsType[*host.Refusal](err); ok {
		switch {
		case refusal.Code == host.CodeNotGranted:
			return fmt.Errorf("this device may not use %s yet. To allow it, run `%s` there", to.Name, refusal.Command)
		case refusal.Code == host.CodeUnpaired:
			return fmt.Errorf("this device is not paired with %s any more. Run `%s host` there and copy the command it prints", to.Name, program)
		case refusal.Code == host.CodeNoConversation:
			return fmt.Errorf("the conversation on %[1]s has ended. If anything was said it is saved there: `%[2]s connect %[1]s --continue` opens it", to.Name, program)
		case refusal.Status == http.StatusTooManyRequests || refusal.Status >= http.StatusInternalServerError:
			return err
		}
		// Not the refusal itself: a window stops trying when explain changes
		// the error it is given.
		return errors.New(refusal.Message)
	}
	if _, ok := errors.AsType[*agentlink.MismatchError](err); ok {
		return fmt.Errorf("%s and this device have versions of Obey Voice that do not work together. Update the older one", to.Name)
	}
	return err
}
