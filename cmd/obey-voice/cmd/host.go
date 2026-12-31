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
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/hostctl"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
	"github.com/Obedience-Corp/obey-voice/internal/service"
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
	background  bool
}

func init() { rootCmd.AddCommand(newHostCmd()) }

func hostDir() string { return hostctl.Dir(config.ConfigDir()) }

func hostClaims() host.Claims { return host.Claims{Dir: filepath.Join(hostDir(), "open")} }

func newHostCmd() *cobra.Command {
	var flags hostFlags
	cmd := &cobra.Command{
		Use:   "host",
		Short: "Let your other devices use Obey Voice on this computer",
		Long: `Let your other devices use Obey Voice on this computer, as if they were here.
The app has all of this under "Use on another device". With that screen open, a
device on the same network can ask to be added, and needs no address or code.

From a terminal, a code pairs a device with this computer. Then allow that
device: it can do anything you can do here, including running commands, so allow
only your own.

  obey-voice host on                   Let devices connect, with no window open
  obey-voice host off                  Stop. Every conversation is saved
  obey-voice host login on             Start when you log in
  obey-voice host status               Is it on, where, and who is connected
  obey-voice host code                 A code for adding a device
  obey-voice host disconnect DEVICE    Close its windows now. It stays allowed
  obey-voice host devices              Paired devices, and which are allowed
  obey-voice host devices grant ID     Allow a device
  obey-voice host devices revoke ID    Stop allowing it, at once
  obey-voice host devices remove ID    Forget it

Each device has its own conversations, and they are saved here with the
others. The host opens no microphone and loads no models.

Alone, "obey-voice host" is the same in this terminal, until Ctrl+C.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := interruptContext(cmd.Context(), nil)
			defer cancel()
			if err := keptHostFlags(cmd, &flags); err != nil {
				return err
			}
			program, err := runHost(ctx, cmd.OutOrStdout(), flags)
			switch {
			case errors.Is(err, errUpdated), errors.Is(err, errUnheard):
				return hostctl.Restart(program)
			case flags.background && err != nil && !errors.Is(err, hostctl.ErrRunning):
				return errors.Join(err, hostctl.Failed(hostDir(), err))
			}
			return err
		},
	}
	cmd.Flags().StringVar(&flags.bind, "bind", "", "IP(s) to listen on, comma-separated (default: this computer's private address + 127.0.0.1)")
	cmd.Flags().IntVar(&flags.port, "port", host.DefaultPort, "Port to listen on")
	cmd.Flags().StringVar(&flags.name, "name", "", "What devices call this computer (default: its name)")
	cmd.Flags().BoolVar(&flags.allowPublic, "allow-public", false, "Allow listening on a non-private address (dangerous)")
	cmd.Flags().BoolVar(&flags.noMDNS, "no-mdns", false, "Do not advertise on the local network. Devices then cannot find this computer when its address changes")
	cmd.Flags().DurationVar(&flags.idle, "idle", hostIdle, "How long a conversation waits for its device to come back")
	cmd.Flags().BoolVar(&flags.background, "background", false, "As the service runs it: print no codes, and restart after an update")
	_ = cmd.Flags().MarkHidden("idle")
	_ = cmd.Flags().MarkHidden("background")
	cmd.AddCommand(newHostDevicesCmd(), newHostConversationCmd(), newHostMeetingCmd(), newHostListenCmd())
	cmd.AddCommand(newHostControlCmds()...)
	return cmd
}

// keptHostFlags fills in what was not given with what is kept for the host,
// so that a device finds it where it was.
func keptHostFlags(cmd *cobra.Command, flags *hostFlags) error {
	control, err := hostControl()
	if err != nil {
		return err
	}
	kept, err := control.Settings()
	if err != nil {
		return err
	}
	given := cmd.Flags().Changed
	if !given("bind") {
		flags.bind = kept.Bind
	}
	if !given("name") {
		flags.name = kept.Name
	}
	if !given("port") && kept.Port != 0 {
		flags.port = kept.Port
	}
	flags.noMDNS = flags.noMDNS || kept.NoMDNS
	return nil
}

// errUpdated is a host that ended to be started again from a newer program.
var errUpdated = errors.New("the program was updated")

// errUnheard is one that ended to be started again because no device finds it.
var errUnheard = errors.New("no device can find this computer")

func runHost(ctx context.Context, out io.Writer, flags hostFlags) (program string, err error) {
	command := config.CurrentProduct().Command
	if program, err = hostctl.Program(command); err != nil {
		return "", err
	}
	creds, err := netapi.LoadOrCreateCredentials(hostDir())
	if err != nil {
		return program, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var server *host.Server
	requests := host.NewRequests()
	name := cmp.Or(strings.TrimSpace(flags.name), hostctl.DefaultName())
	process := &hostctl.Process{
		Credentials: creds, Name: name, Command: command, Program: program, Version: cmp.Or(releaseVersion, "development"), Background: flags.background,
		Conversations: func() []host.Conversation { return server.Conversations() },
		Requests:      requests,
		Busy:          func() bool { return server.Busy() },
		Disconnect:    func(device string) int { return server.Disconnect(device) },
		Stop:          func() { cancel(context.Canceled) },
	}
	if err := process.Claim(); err != nil {
		return program, err
	}
	defer process.Close()
	listeners, err := hostctl.Listen(hostBinds(bindHosts(flags.bind), flags.port), flags.allowPublic)
	if err != nil {
		return program, err
	}
	say := &hostTalk{out: out, process: process}
	server = host.New(host.Options{
		Credentials: creds,
		Requests:    requests,
		Name:        name,
		Program:     command,
		Claims:      hostClaims(),
		Latest: func() string {
			for _, saved := range session.List() {
				if len(saved.Turns) > 0 {
					return saved.ID
				}
			}
			return ""
		},
		Saved:    func(id string) error { _, err := session.Load(id); return err },
		List:     savedOnHost,
		Meetings: hostMeetings(program),
		Personas: hostPersonas(program),
		Settings: hostSettings(),
		Blocked:  process.Blocked,
		WorkDir:  hostWorkDir,
		Command: func(spec host.Spec) *exec.Cmd {
			cmd := exec.Command(program, "host", "conversation",
				"--id", spec.ID, "--socket", spec.Socket, "--device", spec.Device.ID, "--device-name", spec.Device.Name,
				"--resume", spec.Session, "--work-dir", spec.WorkDir, "--persona", spec.Persona, "--text="+strconv.FormatBool(spec.Text), "--idle", flags.idle.String())
			// Ctrl+C here is for the host, which has them end in order.
			service.Detach(cmd)
			return cmd
		},
		On: say.on,
	})
	place := &hostPlace{process: process, server: server, listener: listeners[0], fingerprint: creds.Fingerprint, name: name, quiet: flags.noMDNS,
		register: netapi.StartHostDiscovery, find: netapi.FindHost, say: process.SetNearby}
	defer place.leave()
	if err := place.take(listeners[0]); err != nil {
		fmt.Fprintf(out, "  Not advertised on the local network: %v\n", err)
	}
	if flags.bind == "" {
		go place.follow(ctx, flags.port)
	}
	if err := process.Serve(ctx); err != nil {
		for _, l := range listeners {
			_ = l.Close()
		}
		return program, err
	}
	fmt.Fprintf(out, "\n  %s\n", titleStyle.Render(config.CurrentProduct().Name+" host: "+name))
	if !flags.background {
		go say.codes(ctx)
	}
	if !flags.background && stdinIsTerminal() {
		go func() {
			for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
				say.newCode()
			}
		}()
	}
	if flags.background {
		go process.CheckModels(ctx, config.ModelsDir())
	}
	go process.KeepAwake(ctx)
	go place.hear(ctx, func() {
		// macOS decides for each process, and a new one is asked about afresh.
		if runtime.GOOS == "darwin" && flags.background && !process.CodeWaiting() && server.RefuseIfIdle() {
			cancel(errUnheard)
		}
	})
	told := false
	go process.Watch(ctx, func() {
		switch {
		case flags.background && server.RefuseIfIdle():
			cancel(errUpdated)
		case !flags.background && !told:
			told = true
			say.line(config.CurrentProduct().Name + " was updated. Start this again to use the new version.")
		}
	})
	err = server.Serve(ctx, listeners...)
	if errors.Is(context.Cause(ctx), errUnheard) {
		return program, errUnheard
	}
	if errors.Is(context.Cause(ctx), errUpdated) {
		say.line("Restarting: " + config.CurrentProduct().Name + " was updated.")
		return program, errUpdated
	}
	say.line("Stopped. Every conversation was ended and saved.")
	return program, err
}

func hostBinds(addresses []string, port int) []string {
	binds := make([]string, len(addresses))
	for i, address := range addresses {
		binds[i] = net.JoinHostPort(strings.Trim(address, "[]"), strconv.Itoa(port))
	}
	return binds
}

// savedOnHost is what a device can resume.
func savedOnHost() []host.Saved {
	var out []host.Saved
	for _, s := range session.List() {
		if len(s.Turns) > 0 {
			title := cmp.Or(strings.Join(strings.Fields(s.Summary), " "), "Untitled conversation")
			out = append(out, host.Saved{ID: s.ID, Title: title, Persona: s.SelectedPersonaDisplayName, Turns: len(s.Turns), Updated: s.UpdatedAt})
		}
	}
	return out
}

// hostPlace is where on the network the host is.
type hostPlace struct {
	process     *hostctl.Process
	server      *host.Server
	fingerprint string
	name        string
	quiet       bool // not advertised

	mu       sync.Mutex
	listener net.Listener
	found    *netapi.Discovery
	taken    int // how many times it was given an address
	left     bool

	register func(address, fingerprint, name string) (*netapi.Discovery, error)
	find     func(ctx context.Context, fingerprint string, timeout time.Duration) (string, error)
	say      func(nearby bool, problem string)
}

// take has devices use this listener's address.
func (p *hostPlace) take(listener net.Listener) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.listener = listener
	p.taken++
	at := reachedAt(listener.Addr())
	host, _, _ := net.SplitHostPort(at)
	p.process.SetAddress(shortAddress(at), net.ParseIP(host).IsLoopback())
	p.found.Stop()
	p.found = nil
	p.say(false, "")
	if p.quiet || p.left {
		return nil
	}
	err := p.announce()
	p.say(p.found != nil, "")
	return err
}

// announce starts being announced afresh. Call it with mu held.
func (p *hostPlace) announce() (err error) {
	p.found.Stop()
	p.found, err = p.register(reachedAt(p.listener.Addr()), p.fingerprint, p.name)
	return err
}

const (
	// hearEvery is how often a host that is heard checks that it still is.
	hearEvery = time.Minute
	// unheardEvery is how often one that has long not been heard tries again.
	// Devices that do hear it lose sight of it for a moment each time.
	unheardEvery = 30 * time.Second
	// unheardLong is when to try with a new process, too.
	unheardLong = 2 * time.Minute
)

// hear checks that what is announced can be heard, and otherwise announces it
// again until it is. macOS drops it, with no error, until the person has let
// this program use the local network, and what was begun before that is not
// heard after it either. restart is called each time that did not help for long.
func (p *hostPlace) hear(ctx context.Context, restart func()) {
	var since time.Time // it has not been heard
	missed, taken := 0, -1
	for ctx.Err() == nil {
		p.mu.Lock()
		at := p.listener.Addr().(*net.TCPAddr).IP
		quiet := p.quiet || p.left || at.IsLoopback()
		if p.taken != taken {
			taken, missed = p.taken, 0
		}
		p.mu.Unlock()
		pause := followEvery
		if !quiet {
			found, _ := p.find(ctx, p.fingerprint, followEvery)
			p.mu.Lock()
			switch {
			case p.taken != taken || p.left || ctx.Err() != nil:
			case found != "":
				missed, pause = 0, hearEvery
				p.say(true, "")
			default:
				if missed++; missed == 1 {
					since = time.Now()
					break
				}
				p.say(false, hostctl.UnheardNote(runtime.GOOS))
				_ = p.announce()
				if time.Since(since) >= unheardLong {
					pause = unheardEvery
					restart()
				}
			}
			p.mu.Unlock()
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
	}
}

func (p *hostPlace) leave() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.left = true
	p.found.Stop()
	p.found = nil
}

// followEvery is how often the host checks that it still has its address.
const followEvery = 3 * time.Second

// follow moves the host when this computer's address changes. At login there
// is often no network yet, and a laptop is taken from one to another.
func (p *hostPlace) follow(ctx context.Context, port int) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(followEvery):
		}
		at := p.listener.Addr().(*net.TCPAddr).IP
		now := net.ParseIP(defaultServeBind())
		// Another address turning up beside the one in use is no reason to
		// move, and having none is no reason to give it up.
		if now.Equal(at) || now.IsLoopback() || (!at.IsLoopback() && ownAddress(at)) {
			continue
		}
		next, err := netapi.Listen(hostBinds([]string{now.String()}, port), false)
		if err != nil {
			continue
		}
		if at.IsLoopback() {
			// Programs on this computer keep using that one.
			p.server.Add(next[0])
		} else {
			p.server.Swap(p.listener, next[0])
		}
		if err := p.take(next[0]); err != nil {
			fmt.Fprintln(os.Stderr, config.CurrentProduct().Command+": not advertised on the local network:", err)
		}
	}
}

func ownAddress(ip net.IP) bool {
	addrs, err := net.InterfaceAddrs()
	return err != nil || slices.ContainsFunc(addrs, func(a net.Addr) bool {
		own, ok := a.(*net.IPNet)
		return ok && own.IP.Equal(ip)
	})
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
	process *hostctl.Process

	mu  sync.Mutex
	out io.Writer
}

func (t *hostTalk) line(format string, args ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	fmt.Fprintf(t.out, "  "+format+"\n", args...)
}

func (t *hostTalk) newCode() {
	if _, err := t.process.Code(true); err != nil {
		t.line("No pairing code: %v", err)
	}
}

func (t *hostTalk) on(e host.Event) {
	program := config.CurrentProduct().Command
	switch e.What {
	case host.Paired:
		t.line("%s is paired. To let it use this computer, commands included:\n\n    %s\n", e.Device.Name, keyStyle.Render(program+" host devices grant "+e.Device.ID))
		t.process.Used()
	case host.Added:
		t.line("%s was allowed to use this computer.", e.Device.Name)
	case host.Disconnected:
		t.line("%s was disconnected. It is still allowed.", e.Device.Name)
	case host.Opened:
		t.line("%s opened a conversation.", e.Device.Name)
	case host.Closed:
		t.line("A conversation of %s's ended.", e.Device.Name)
	case host.Removed:
		t.line("%s is no longer allowed. Its conversations are being saved and ended.", e.Device.Name)
	}
}

// codes prints a pairing code, and another when that one is used or replaced,
// or the address has changed. A host in the background prints none: what it
// prints goes to a log.
func (t *hostTalk) codes(ctx context.Context) {
	var shown string
	expires := time.NewTimer(0)
	defer expires.Stop()
	for {
		code, err := t.process.Code(false)
		if err != nil {
			t.line("No pairing code: %v", err)
			return
		}
		if code.Command != shown {
			shown = code.Command
			t.line("To pair a device, run this on it:\n\n    %s\n\n  %s\n",
				keyStyle.Render(code.Command), dimStyle.Render("It works once, for ten minutes. Enter prints a new one."))
			expires.Reset(time.Until(code.Expires))
		}
	wait:
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.process.Changed():
				break wait
			case <-expires.C:
				t.line("%s", dimStyle.Render("The pairing code has expired. Enter prints a new one."))
			}
		}
	}
}

func newHostDevicesCmd() *cobra.Command {
	var asJSON bool
	list := func(cmd *cobra.Command, _ []string) error {
		if asJSON {
			control, err := hostControl()
			if err != nil {
				return err
			}
			status, err := control.Status(cmd.Context())
			if err != nil {
				return err
			}
			return writeJSON(cmd, status.Devices)
		}
		devices, err := netapi.PairedDevices(hostDir())
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if len(devices) == 0 {
			fmt.Fprintf(out, "No paired devices. `%s host code` prints the command that pairs one.\n", config.CurrentProduct().Command)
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
	devices.PersistentFlags().BoolVar(&asJSON, "json", false, "Print it as JSON, for a program")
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
