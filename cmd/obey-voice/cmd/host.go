//go:build !integration

package cmd

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/session"
)

// hostIdle is how long a conversation waits for its device to come back.
const hostIdle = 10 * time.Minute

type hostFlags struct {
	bind        string
	port        int
	name        string
	allowPublic bool
	noMDNS      bool
	idle        time.Duration
}

func init() { rootCmd.AddCommand(newHostCmd()) }

func hostDir() string { return filepath.Join(config.ConfigDir(), "host") }

func hostClaims() host.Claims { return host.Claims{Dir: filepath.Join(hostDir(), "open")} }

func newHostCmd() *cobra.Command {
	var flags hostFlags
	cmd := &cobra.Command{
		Use:   "host",
		Short: "Let your other devices use Obey Voice on this computer",
		Long: `Let your other devices use Obey Voice on this computer, as if they were here.

It prints a command to run on the other device, which pairs the two. Then
allow that device with "obey-voice host devices grant": it can do anything you
can do here, including running commands, so allow only your own.

Each device has its own conversations, and they are saved here with the
others. This program opens no microphone and loads no models; it runs in the
foreground, and Ctrl+C has every conversation save and end.

  obey-voice host                      Let devices connect
  obey-voice host devices              Paired devices, and which are allowed
  obey-voice host devices grant ID     Allow a device
  obey-voice host devices revoke ID    Stop allowing it, at once
  obey-voice host devices remove ID    Forget it`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !config.IsObeyVoice() {
				return errors.New("host is for Obey Voice itself")
			}
			if !agentlink.Supported() {
				return errors.New("this system cannot be the host yet. It can connect to one on macOS or Linux")
			}
			ctx, cancel := interruptContext(cmd.Context(), nil)
			defer cancel()
			return runHost(ctx, cmd.OutOrStdout(), flags)
		},
	}
	cmd.Flags().StringVar(&flags.bind, "bind", "", "IP(s) to listen on, comma-separated (default: this computer's private address + 127.0.0.1)")
	cmd.Flags().IntVar(&flags.port, "port", host.DefaultPort, "Port to listen on")
	cmd.Flags().StringVar(&flags.name, "name", "", "What devices call this computer (default: its name)")
	cmd.Flags().BoolVar(&flags.allowPublic, "allow-public", false, "Allow listening on a non-private address (dangerous)")
	cmd.Flags().BoolVar(&flags.noMDNS, "no-mdns", false, "Do not advertise on the local network. Devices then cannot find this computer when its address changes")
	cmd.Flags().DurationVar(&flags.idle, "idle", hostIdle, "How long a conversation waits for its device to come back")
	_ = cmd.Flags().MarkHidden("idle")
	cmd.AddCommand(newHostDevicesCmd(), newHostConversationCmd())
	return cmd
}

func runHost(ctx context.Context, out io.Writer, flags hostFlags) error {
	creds, err := netapi.LoadOrCreateCredentials(hostDir())
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find this program: %w", err)
	}
	addresses := bindHosts(flags.bind)
	binds := make([]string, len(addresses))
	for i, address := range addresses {
		binds[i] = net.JoinHostPort(strings.Trim(address, "[]"), strconv.Itoa(flags.port))
	}
	listeners, err := netapi.Listen(binds, flags.allowPublic)
	if err != nil {
		return err
	}
	name := cmp.Or(strings.TrimSpace(flags.name), computerName())
	reached := reachedAt(listeners[0].Addr())
	say := &hostTalk{out: out, creds: creds, address: shortAddress(reached), again: make(chan struct{}, 1)}
	server := host.New(host.Options{
		Credentials: creds,
		Name:        name,
		Program:     config.CurrentProduct().Command,
		Claims:      hostClaims(),
		Latest: func() string {
			for _, saved := range session.List() {
				if len(saved.Turns) > 0 {
					return saved.ID
				}
			}
			return ""
		},
		Saved:   func(id string) error { _, err := session.Load(id); return err },
		WorkDir: hostWorkDir,
		Command: func(spec host.Spec) *exec.Cmd {
			cmd := exec.Command(exe, "host", "conversation",
				"--id", spec.ID, "--socket", spec.Socket, "--device", spec.Device.ID, "--device-name", spec.Device.Name,
				"--resume", spec.Session, "--work-dir", spec.WorkDir, "--persona", spec.Persona, "--text="+strconv.FormatBool(spec.Text), "--idle", flags.idle.String())
			// Ctrl+C here is for the host, which has them end in order.
			detach(cmd)
			return cmd
		},
		On: say.on,
	})
	if !flags.noMDNS {
		disc, err := netapi.StartHostDiscovery(reached, creds.Fingerprint, name)
		if err != nil {
			fmt.Fprintf(out, "  Not advertised on the local network: %v\n", err)
		}
		defer disc.Stop()
	}
	fmt.Fprintf(out, "\n  %s\n", titleStyle.Render("Obey Voice host: "+name))
	go say.codes(ctx)
	if stdinIsTerminal() {
		go func() {
			for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
				say.newCode()
			}
		}()
	}
	err = server.Serve(ctx, listeners...)
	say.line("Stopped. Every conversation was ended and saved.")
	return err
}

// reachedAt is the address a device uses for a listener. One that takes every
// interface has none of its own.
func reachedAt(addr net.Addr) string {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok || !tcp.IP.IsUnspecified() {
		return addr.String()
	}
	return net.JoinHostPort(defaultServeBind(), strconv.Itoa(tcp.Port))
}

// shortAddress leaves out the port a device would try anyway.
func shortAddress(address string) string {
	if at, port, err := net.SplitHostPort(address); err == nil && port == strconv.Itoa(host.DefaultPort) {
		return at
	}
	return address
}

func hostWorkDir(dir string) error {
	if !filepath.IsAbs(dir) && dir != "~" && !strings.HasPrefix(dir, "~/") {
		return fmt.Errorf("give the whole path of the folder, or one that starts with ~/: %q", dir)
	}
	_, err := config.ResolveWorkDirInfo(nil, dir)
	return err
}

// hostTalk is what the host prints for the person at it.
type hostTalk struct {
	creds   *netapi.Credentials
	address string
	again   chan struct{}

	mu  sync.Mutex
	out io.Writer
}

func (t *hostTalk) line(format string, args ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	fmt.Fprintf(t.out, "  "+format+"\n", args...)
}

func (t *hostTalk) newCode() {
	select {
	case t.again <- struct{}{}:
	default:
	}
}

func (t *hostTalk) on(e host.Event) {
	program := config.CurrentProduct().Command
	switch e.What {
	case host.Paired:
		t.line("%s is paired. To let it use this computer, commands included:\n\n    %s\n", e.Device.Name, keyStyle.Render(program+" host devices grant "+e.Device.ID))
		t.newCode()
	case host.Opened:
		t.line("%s opened a conversation.", e.Device.Name)
	case host.Closed:
		t.line("A conversation of %s's ended.", e.Device.Name)
	case host.Removed:
		t.line("%s is no longer allowed. Its conversations are being saved and ended.", e.Device.Name)
	}
}

// codes prints a pairing code, and another when that one is used or asked for.
func (t *hostTalk) codes(ctx context.Context) {
	for {
		pairing, err := t.creds.RefreshPairingCode()
		if err != nil {
			t.line("No pairing code: %v", err)
			return
		}
		code, err := host.JoinCode(pairing.Code, t.creds.Fingerprint)
		if err != nil {
			t.line("No pairing code: %v", err)
			return
		}
		t.line("To pair a device, run this on it:\n\n    %s\n\n  %s\n",
			keyStyle.Render(config.CurrentProduct().Command+" connect "+t.address+" --code "+code),
			dimStyle.Render("It works once, for ten minutes. Enter prints a new one."))
		expires := time.NewTimer(time.Until(pairing.ExpiresAt))
	wait:
		for {
			select {
			case <-ctx.Done():
				expires.Stop()
				return
			case <-t.again:
				expires.Stop()
				break wait
			case <-expires.C:
				t.line("%s", dimStyle.Render("The pairing code has expired. Enter prints a new one."))
			}
		}
	}
}

func newHostDevicesCmd() *cobra.Command {
	list := func(cmd *cobra.Command, _ []string) error {
		devices, err := netapi.PairedDevices(hostDir())
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if len(devices) == 0 {
			fmt.Fprintln(out, "No paired devices. `obey-voice host` prints the command that pairs one.")
			return nil
		}
		netapi.SortDevices(devices)
		for _, d := range devices {
			allowed := "not allowed"
			if d.Full {
				allowed = "allowed"
			}
			fmt.Fprintf(out, "%s  %-11s  %s, seen %s\n", d.ID, allowed, d.DeviceName, ago(time.Since(d.LastSeen)))
		}
		return nil
	}
	devices := &cobra.Command{
		Use: "devices", Short: "See, allow and remove the devices paired with this computer", Args: cobra.NoArgs, RunE: list,
	}
	devices.AddCommand(&cobra.Command{Use: "list", Short: "Paired devices, and which are allowed", Args: cobra.NoArgs, RunE: list})
	change := func(use, short, done string, do func(dir, id string) error) {
		devices.AddCommand(&cobra.Command{
			Use: use + " ID", Short: short, Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				name := args[0]
				if known, err := netapi.PairedDevices(hostDir()); err == nil {
					for _, d := range known {
						if d.ID == args[0] {
							name = d.DeviceName
						}
					}
				}
				if err := do(hostDir(), args[0]); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), done+"\n", name)
				return nil
			},
		})
	}
	change("grant", "Let a device do anything you can do here, commands included", "%s is allowed.",
		func(dir, id string) error { return netapi.PermitFull.Set(dir, id, true) })
	change("revoke", "Stop allowing a device. Its conversations are saved and ended at once", "%s is no longer allowed.",
		func(dir, id string) error { return netapi.PermitFull.Set(dir, id, false) })
	change("remove", "Forget a device. It has to pair again", "%s is removed.", netapi.RemoveDevice)
	return devices
}
