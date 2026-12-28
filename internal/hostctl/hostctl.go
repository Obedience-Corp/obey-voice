// Package hostctl is this computer's host as its owner sees it: whether other
// devices may connect, whether that starts at login, the code that adds a
// device, and which devices are allowed. The command, the terminal app and the
// desktop app are all thin over it, and one turning something on shows as on
// in the others.
//
// The host is a process of its own (`obey-voice host`). Process is its side of
// this, and Host is everyone else's: they meet at a socket that only this
// user's programs on this computer can reach.
package hostctl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/host"
	"github.com/Obedience-Corp/obey-voice/internal/localsocket"
	"github.com/Obedience-Corp/obey-voice/internal/netapi"
	"github.com/Obedience-Corp/obey-voice/internal/service"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// Status is everything a screen about the host shows.
type Status struct {
	// Supported is false on a system that cannot be the host.
	Supported bool `json:"supported"`
	// On says whether devices can connect now, and AtLogin whether that starts
	// when the user logs in. Each is its own choice.
	On      bool `json:"on"`
	AtLogin bool `json:"at_login"`
	// LoginSupported is false where nothing can start it at login.
	LoginSupported bool `json:"login_supported"`
	// Background is false for a host someone started in a terminal, which
	// ends with it.
	Background bool `json:"background"`
	// Name is what devices call this computer.
	Name string `json:"name"`
	// Address is what a device connects to, "" while it is off. LocalOnly
	// says there is no network that another device could reach it on.
	Address   string    `json:"address,omitempty"`
	LocalOnly bool      `json:"local_only,omitempty"`
	Since     time.Time `json:"since,omitzero"`
	Version   string    `json:"version,omitempty"`
	// Updated says the program was replaced since the host started. It
	// restarts by itself once no conversation is open, unless someone started
	// it in a terminal.
	Updated bool `json:"updated,omitempty"`
	// Conversations is how many are open. Turning the host off ends them.
	Conversations int `json:"conversations"`
	// Code is the last code made that has not been used. It may have expired.
	Code    *Code    `json:"code,omitempty"`
	Devices []Device `json:"devices"`
	// Request is a device that asks to be added, for a person to compare its
	// digits and answer: Host.Answer.
	Request *host.Request `json:"request,omitempty"`
	// Nearby says that devices on the same network find this computer by
	// themselves, and can ask. Without it they need the address and a code.
	Nearby bool `json:"nearby"`
	// NearbyProblem is why they do not, where they should.
	NearbyProblem string `json:"nearby_problem,omitempty"`
	// ShellKeys are the API keys that this program was given by its shell and
	// the host was not, by name. Conversations from other devices do not have
	// them: a login service gets nothing that a shell sets.
	ShellKeys []string `json:"shell_keys,omitempty"`
	// Problem is why a host that should be running is not or, while On, what
	// keeps it from working, in whole sentences.
	Problem string `json:"problem,omitempty"`
}

// Code adds one device, once.
type Code struct {
	Code    string    `json:"code"`
	Address string    `json:"address"`
	Expires time.Time `json:"expires"`
	// Command is the two as a command for the other device's terminal, which
	// its app takes too.
	Command string `json:"command"`
}

// Expired says whether it is too late to use.
func (c Code) Expired() bool { return !time.Now().Before(c.Expires) }

// Device is a paired device.
type Device struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Allowed devices can do anything the user can do at this computer. Being
	// paired alone allows nothing.
	Allowed bool `json:"allowed"`
	// Connected says it has a window open now, and Conversations how many of
	// its conversations are running, with a window or waiting for one.
	Connected     bool      `json:"connected"`
	Conversations int       `json:"conversations"`
	Paired        time.Time `json:"paired"`
	LastSeen      time.Time `json:"last_seen"`
}

// Settings are how the host listens. They are kept, so that it is the same
// every time it is turned on.
type Settings struct {
	Name string `json:"name,omitempty"` // "" is the computer's own
	Bind string `json:"bind,omitempty"` // "" is its private address
	Port int    `json:"port,omitempty"` // 0 is host.DefaultPort
	// NoMDNS keeps it from being advertised on the local network.
	NoMDNS bool `json:"no_mdns,omitempty"`
	// Program is the one it was last turned on with.
	Program string `json:"program,omitempty"`
}

// runner starts and stops the host's process: service.Job, or a stand-in.
type runner interface {
	Supported() bool
	Start(context.Context) error
	Stop(context.Context) error
	AtLogin() (bool, error)
	SetAtLogin(context.Context, bool) error
}

// Host is the host of one config directory.
type Host struct {
	dir     string
	command string
	program string
	runner  runner
	spawn   func() error // for a system without services
}

// Dir is where the host of a config directory keeps what it has.
func Dir(configDir string) string { return filepath.Join(configDir, "host") }

// New is the host of a config directory. command is what a person types to run
// Obey Voice, and program the engine that the host runs: see Program.
func New(configDir, command, program string) *Host {
	h := &Host{dir: Dir(configDir), command: command, program: program}
	job := &service.Job{
		Label: label(configDir), Description: config.CurrentProduct().Name + ", for this user's other devices",
		Executable: program, Args: []string{"host", "--background"},
		// A login service gets neither: the first finds the programs that
		// conversations use, and the second their settings.
		Env: append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + homeDir()}, netapi.DemoEnv()...),
		Dir: h.dir, Log: logName,
	}
	h.runner = job
	h.spawn = func() error { return spawn(job) }
	return h
}

const logName = "host.log"

func homeDir() string {
	home, _ := os.UserHomeDir()
	return home
}

// label is the service's name. The system knows one for each user and not for
// each config directory, so that of any but the user's own is part of it.
func label(configDir string) string {
	const name = "obey-voice-host"
	if me, err := user.Current(); err == nil && configDir == filepath.Join(me.HomeDir, ".obey", "agents", "voice", "obey-voice") {
		return name
	}
	return name + "-" + shortHash(configDir)
}

func shortHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:4])
}

// Program is this program by a name that goes on being right after an update:
// the one the shell finds as command, when that is this one. The file itself
// can be in a folder that is named for its version and goes with it.
func Program(command string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find this program: %w", err)
	}
	if named, err := exec.LookPath(command); err == nil && filepath.IsAbs(named) && sameFile(named, exe) {
		return named, nil
	}
	return exe, nil
}

func sameFile(a, b string) bool {
	first, errFirst := os.Stat(a)
	second, errSecond := os.Stat(b)
	return errFirst == nil && errSecond == nil && os.SameFile(first, second)
}

// ComputerName is what this computer is called, without its network's part.
func ComputerName() string {
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	if name == "" {
		name = "computer"
	}
	return name
}

// DefaultName is what devices call the host until it is given a name. A product
// goes by its own: the computer's is that of the Obey Voice host beside it, and
// a device with both could not tell them apart.
func DefaultName() string {
	if !config.IsObeyVoice() {
		return config.CurrentProduct().Name
	}
	return ComputerName()
}

// Settings are the ones kept.
func (h *Host) Settings() (Settings, error) { return readSettings(h.dir) }

func readSettings(dir string) (s Settings, err error) {
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err != nil {
		return s, fmt.Errorf("read the host's settings: %w", err)
	}
	return s, nil
}

// SaveSettings keeps settings for the next time the host is turned on.
func (h *Host) SaveSettings(s Settings) error { return writeJSON(h.dir, "settings.json", s) }

func writeJSON(dir, name string, what any) error {
	if err := privateDir(dir); err != nil {
		return err
	}
	data, err := json.MarshalIndent(what, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".saving-*")
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, name))
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// Status is how things are now. It is made from files and one answer from the
// host, so it can be asked often.
func (h *Host) Status(ctx context.Context) (Status, error) {
	if !localsocket.Supported() {
		return Status{Devices: []Device{}}, nil
	}
	s, running, err := h.running(ctx)
	if err != nil && !errors.Is(err, localsocket.ErrNobody) {
		return s, err
	}
	s.Supported, s.On, s.LoginSupported = true, err == nil, h.runner.Supported()
	if s.LoginSupported {
		if s.AtLogin, err = h.runner.AtLogin(); err != nil {
			return s, err
		}
	}
	settings, err := h.Settings()
	if err != nil {
		return s, err
	}
	if !s.On {
		s.Name = settings.Name
		if s.Name == "" {
			s.Name = DefaultName()
		}
		s.Problem = h.problem(s.AtLogin, settings.Program)
	}
	devices, err := netapi.PairedDevices(h.dir)
	if err != nil {
		return s, err
	}
	netapi.SortDevices(devices)
	s.Devices = make([]Device, 0, len(devices))
	for _, d := range devices {
		device := Device{ID: d.ID, Name: d.DeviceName, Allowed: d.Full, Paired: d.CreatedAt, LastSeen: d.LastSeen}
		for _, c := range running {
			if c.Device.ID == d.ID {
				device.Conversations++
				device.Connected = device.Connected || c.Links > 0
			}
		}
		s.Devices = append(s.Devices, device)
	}
	return s, nil
}

func (h *Host) problem(atLogin bool, program string) string {
	if failed := readFailure(h.dir); failed != nil {
		return failed.Error()
	}
	if atLogin && program != "" {
		if _, err := os.Stat(program); errors.Is(err, os.ErrNotExist) {
			return "The program it starts at login is gone. Turn it on again to use this one"
		}
	}
	return ""
}

// watchEvery is how soon a change is noticed, whoever made it.
const watchEvery = 400 * time.Millisecond

// Update is a Status, or why there is none.
type Update struct {
	Status Status
	Err    error
}

// Watch sends the status now and each time it changes, until ctx ends and the
// channel is closed. The same status comes again when its code expires, and
// each minute, for a screen that shows how long ago something was.
func (h *Host) Watch(ctx context.Context) <-chan Update {
	out := make(chan Update)
	go func() {
		defer close(out)
		var last *Update
		var sent time.Time
		for {
			status, err := h.Status(ctx)
			now := Update{status, err}
			if ctx.Err() != nil {
				return
			}
			if last == nil || !same(*last, now) || outdated(now.Status, sent, time.Now()) {
				select {
				case out <- now:
					last, sent = &now, time.Now()
				case <-ctx.Done():
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(watchEvery):
			}
		}
	}()
	return out
}

// outdated says whether what was shown at sent no longer reads the same.
func outdated(s Status, sent, now time.Time) bool {
	expired := s.Code != nil && sent.Before(s.Code.Expires) && !now.Before(s.Code.Expires)
	return expired || now.Sub(sent) >= time.Minute
}

func same(a, b Update) bool {
	if a.Err != nil || b.Err != nil {
		return a.Err != nil && b.Err != nil && a.Err.Error() == b.Err.Error()
	}
	return reflect.DeepEqual(a.Status, b.Status)
}

const (
	startWait = 20 * time.Second
	// stopWait covers every conversation saving.
	stopWait = 45 * time.Second
)

// PortError is a port that another program has.
type PortError struct {
	Port int `json:"port"`
	// Free is another that nothing has, or 0.
	Free int `json:"free,omitempty"`
}

func (e *PortError) Error() string {
	return fmt.Sprintf("Another program on this computer is using port %d", e.Port)
}

// TurnOn lets devices connect, and goes on after this program has ended. It
// returns once they can. One that is on already is left as it is.
func (h *Host) TurnOn(ctx context.Context) error {
	if !localsocket.Supported() {
		return ErrUnsupported
	}
	if h.answers(ctx) {
		return nil
	}
	settings, err := h.Settings()
	if err != nil {
		return err
	}
	settings.Program = h.program
	if err := h.SaveSettings(settings); err != nil {
		return err
	}
	if err := clearFailure(h.dir); err != nil {
		return err
	}
	logged := fileSize(h.LogPath())
	start := h.runner.Start
	if !h.runner.Supported() {
		start = func(context.Context) error { return h.spawn() }
	}
	if err := start(ctx); err != nil {
		return fmt.Errorf("start it in the background: %w", err)
	}
	for deadline := time.Now().Add(startWait); ; {
		if h.answers(ctx) {
			return nil
		}
		failed := readFailure(h.dir)
		if failed == nil && time.Now().After(deadline) {
			failed = notStarted(runtime.GOOS, h.LogPath(), fileSize(h.LogPath()) != logged)
		}
		if failed != nil {
			// Left alone it would be tried over and over.
			if h.runner.Supported() {
				_ = h.runner.Stop(context.WithoutCancel(ctx))
			}
			_ = clearFailure(h.dir)
			return failed
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func notStarted(system, log string, logged bool) error {
	switch {
	case logged:
		return fmt.Errorf("it did not start. %s may say why", log)
	case system == "darwin":
		return errors.New("it did not start, and said nothing. macOS may be asking whether it may read files: look for its message, choose Allow, and turn this on again")
	default:
		return errors.New("it did not start. `journalctl --user` may say why")
	}
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

// ErrUnsupported is a system that cannot be the host.
var ErrUnsupported = errors.New("this system cannot let other devices connect yet. It can connect to a computer with macOS or Linux")

// LogPath is where a host in the background prints, except under systemd,
// which keeps it in its journal.
func (h *Host) LogPath() string { return filepath.Join(h.dir, logName) }

// TurnOff has every conversation save and end, and then stops letting devices
// connect. ended is how many conversations that was. Starting at login is left
// as it is.
func (h *Host) TurnOff(ctx context.Context) (ended int, err error) {
	var answer stopped
	err = h.ask(ctx, "POST", "/stop", nil, &answer)
	if err != nil && !errors.Is(err, localsocket.ErrNobody) {
		return 0, err
	}
	for deadline := time.Now().Add(stopWait); h.answers(ctx); {
		if time.Now().After(deadline) {
			return answer.Conversations, errors.New("it is still saving a conversation. Try again in a moment")
		}
		select {
		case <-ctx.Done():
			return answer.Conversations, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	if h.runner.Supported() {
		// It has ended, and this has the system forget it. One that keeps
		// failing to start is stopped here.
		if err := h.runner.Stop(ctx); err != nil {
			return answer.Conversations, err
		}
	}
	return answer.Conversations, clearFailure(h.dir)
}

// SetAtLogin has devices let in from login on, or not. It changes nothing now.
func (h *Host) SetAtLogin(ctx context.Context, on bool) error {
	if !h.runner.Supported() {
		return service.ErrUnsupported
	}
	if on {
		settings, err := h.Settings()
		if err != nil {
			return err
		}
		settings.Program = h.program
		if err := h.SaveSettings(settings); err != nil {
			return err
		}
	}
	return h.runner.SetAtLogin(ctx, on)
}

// ErrOff is something only a host that is on can do.
var ErrOff = errors.New("other devices cannot connect now. Turn it on first")

// Code is the code that adds a device: the one there is while it can be used,
// and otherwise a new one. fresh makes a new one either way, and the one
// before it stops working.
func (h *Host) Code(ctx context.Context, fresh bool) (Code, error) {
	var code Code
	err := h.ask(ctx, "POST", "/code", codeRequest{fresh}, &code)
	if errors.Is(err, localsocket.ErrNobody) {
		return code, ErrOff
	}
	return code, err
}

// attendAgain is how soon a screen tells a host that has started again that it
// is there.
const attendAgain = 500 * time.Millisecond

// Attend has the host take requests from devices to be added, until ctx ends:
// a screen that shows Status.Request is open in this program. The host knows
// by a connection that ends with the program, however that ends.
func (h *Host) Attend(ctx context.Context) {
	for ctx.Err() == nil {
		if response, err := h.request(ctx, "GET", "/attend", nil); err == nil {
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
		}
		select {
		case <-ctx.Done():
		case <-time.After(attendAgain):
		}
	}
}

// Answer allows or refuses the device that asks. Only call it for someone at
// this computer who compared the digits. Allowing is what adds the device, and
// it can then do anything the user can do here. The error is why it was not
// added: host.ErrNotAsking when it had given up.
func (h *Host) Answer(ctx context.Context, request string, allow bool) error {
	var got answered
	err := h.ask(ctx, "POST", "/answer", answerRequest{request, allow}, &got)
	switch {
	case errors.Is(err, localsocket.ErrNobody):
		return ErrOff
	case err == nil && got.Problem == host.ErrNotAsking.Error():
		return host.ErrNotAsking
	case err == nil && got.Problem != "":
		return errors.New(got.Problem)
	}
	return err
}

// Disconnect closes the windows of a device and leaves it allowed. They do not
// connect again by themselves, and its conversations wait as they do when it
// leaves them. closed is how many conversations had a window.
func (h *Host) Disconnect(ctx context.Context, id string) (closed int, err error) {
	var got disconnected
	err = h.ask(ctx, "POST", "/disconnect", disconnectRequest{id}, &got)
	if errors.Is(err, localsocket.ErrNobody) {
		err = ErrOff
	}
	return got.Conversations, err
}

// ErrOlder is a host that was started by an older version, and has not
// restarted yet.
var ErrOlder = errors.New("an older version of Obey Voice still lets the devices connect. It restarts into this one once no conversation is open")

// Allow lets a paired device do anything the user can do at this computer,
// commands included. Only call it for someone at this computer who asked to.
func (h *Host) Allow(id string) error { return netapi.PermitFull.Set(h.dir, id, true) }

// Disallow takes that away. The device's windows close at once, and its
// conversations are saved and ended.
func (h *Host) Disallow(id string) error { return netapi.PermitFull.Set(h.dir, id, false) }

// Remove forgets a device, which has to pair again.
func (h *Host) Remove(id string) error { return netapi.RemoveDevice(h.dir, id) }

func (h *Host) answers(ctx context.Context) bool {
	_, _, err := h.running(ctx)
	return err == nil
}

// running is what the host itself says. ErrNobody when there is none.
func (h *Host) running(ctx context.Context) (Status, []host.Conversation, error) {
	var answer processStatus
	err := h.ask(ctx, "GET", "/status", nil, &answer)
	answer.Status.Conversations = len(answer.Running)
	if err == nil {
		answer.ShellKeys = slices.DeleteFunc(apiKeys(), func(key string) bool { return slices.Contains(answer.Keys, key) })
	}
	return answer.Status, answer.Running, err
}

// apiKeys are the names of the API keys in this program's environment.
func apiKeys() []string {
	var keys []string
	for _, env := range os.Environ() {
		if name, value, _ := strings.Cut(env, "="); value != "" && strings.HasSuffix(name, "_API_KEY") {
			keys = append(keys, name)
		}
	}
	slices.Sort(keys)
	return keys
}

// KeysNote tells the person about Status.ShellKeys.
func KeysNote(keys []string) string {
	names := strings.Join(keys[:min(len(keys), 3)], ", ")
	if more := len(keys) - 3; more > 0 {
		names += fmt.Sprintf(" and %d more", more)
	}
	return "Conversations from your devices do not have " + names + ", set only in your shell. A model that needs it will fail there: sign in to its own program, or save the key in Settings."
}

// spawn runs the job as a process that outlives this one.
func spawn(job *service.Job) error {
	if err := privateDir(job.Dir); err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(job.Dir, job.Log), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(job.Executable, job.Args...)
	cmd.Stdout, cmd.Stderr = log, log
	service.Detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// failure is why a host in the background did not start, left where the
// program that turned it on finds it.
type failure struct {
	Message string     `json:"message"`
	Port    *PortError `json:"port,omitempty"`
}

const failureName = "failure.json"

// readFailure is nil when none was left.
func readFailure(dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, failureName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var f failure
	if err == nil {
		err = json.Unmarshal(data, &f)
	}
	switch {
	case err != nil:
		return err
	case f.Port != nil:
		return f.Port
	}
	return errors.New(f.Message)
}

func clearFailure(dir string) error {
	if err := os.Remove(filepath.Join(dir, failureName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Listen is netapi.Listen, with a *PortError for a port another program has.
func Listen(binds []string, allowPublic bool) ([]net.Listener, error) {
	listeners, err := netapi.Listen(binds, allowPublic)
	if !errors.Is(err, syscall.EADDRINUSE) {
		return listeners, err
	}
	_, text, _ := net.SplitHostPort(binds[0])
	port, _ := strconv.Atoi(text)
	inUse := &PortError{Port: port}
	for other := port + 1; other <= min(port+20, 65535); other++ {
		var all []string
		for _, bind := range binds {
			at, _, _ := net.SplitHostPort(bind)
			all = append(all, net.JoinHostPort(at, strconv.Itoa(other)))
		}
		if free, err := netapi.Listen(all, allowPublic); err == nil {
			for _, l := range free {
				_ = l.Close()
			}
			inUse.Free = other
			break
		}
	}
	return nil, inUse
}

// OnPort keeps another port for the host, for one that was in use.
func (h *Host) OnPort(port int) error {
	settings, err := h.Settings()
	if err != nil {
		return err
	}
	settings.Port = port
	return h.SaveSettings(settings)
}

// UnheardNote is why devices do not find a host that announces itself.
func UnheardNote(goos string) string {
	if goos == "darwin" {
		return "Devices cannot find this computer yet. If macOS asks whether " + config.CurrentProduct().Command + " may find devices on your local network, choose Allow. It is also in System Settings > Privacy & Security > Local Network. An address and code work without it."
	}
	return "Devices cannot find this computer: something, such as a firewall, keeps it from being announced on the local network. An address and code work without it."
}

// InUse is how Status is said in a word or two, beside the way to its screen.
func (s Status) InUse() string {
	switch {
	case !s.Supported && !s.On:
		return ""
	case !s.On:
		return "Off"
	}
	var names []string
	for _, d := range s.Devices {
		if d.Connected {
			names = append(names, d.Name)
		}
	}
	switch {
	case s.Request != nil:
		return "On · " + s.Request.Name + " asks"
	case len(names) == 0:
		return "On"
	case len(names) == 1:
		return "On · " + names[0] + " connected"
	}
	return fmt.Sprintf("On · %s and %d more connected", names[0], len(names)-1)
}

// Waiting are the devices that are paired and not allowed yet.
func (s Status) Waiting() []Device {
	return slices.DeleteFunc(slices.Clone(s.Devices), func(d Device) bool { return d.Allowed })
}
