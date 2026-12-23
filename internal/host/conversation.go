package host

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/localsocket"
)

const (
	// startWait is how long a conversation has to answer on its socket. It
	// does so before it loads anything.
	startWait = 30 * time.Second
	// endWait is how long one that was told to end has to save.
	endWait = 20 * time.Second
	// keptLogs is how many conversations' logs are kept.
	keptLogs = 20
)

// Spec is a conversation to start.
type Spec struct {
	ID     string
	Socket string
	Device Device
	// Session is the saved conversation to open, or "" for a new one.
	Session string
	WorkDir string
	Persona string
	// Text is a conversation without sound.
	Text bool
}

// conversationSocket is where the conversation named by id is served.
func conversationSocket(id string) string {
	const dir = "ov-host"
	name := id + ".sock"
	return localsocket.Fit(filepath.Join(localsocket.Dir(dir), name), dir, name)
}

// conversation is one running process and the links to it.
type conversation struct {
	id      string
	device  Device
	text    bool
	started time.Time
	socket  string
	process *os.Process
	// lifeline is the process's standard input. It closing, because the host
	// closed it or because the host is gone, tells the process to save and
	// end.
	lifeline io.Closer
	done     chan struct{}
	ending   sync.Once

	mu    sync.Mutex
	links map[context.Context]context.CancelCauseFunc
	cut   error
	// disconnected is a person here having closed the windows, until the
	// person at the device goes back. refused is when a window that was
	// reconnecting was first told so.
	disconnected bool
	refused      time.Time
}

// begin starts a conversation's process and waits until it answers.
func begin(ctx context.Context, cmd *exec.Cmd, spec Spec, logPath string) (*conversation, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return nil, err
	}
	pruneLogs(filepath.Dir(logPath))
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	cmd.Stdout, cmd.Stderr = log, log
	lifeline, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start the conversation: %w", err)
	}
	c := &conversation{
		id: spec.ID, device: spec.Device, text: spec.Text, started: time.Now(), socket: spec.Socket,
		process: cmd.Process, lifeline: lifeline, done: make(chan struct{}),
		links: make(map[context.Context]context.CancelCauseFunc),
	}
	go func() {
		_ = cmd.Wait()
		_ = os.Remove(c.socket)
		close(c.done)
	}()
	ctx, cancel := context.WithTimeout(ctx, startWait)
	defer cancel()
	for !localsocket.Answers(spec.Socket) {
		select {
		case <-c.done:
			return nil, fmt.Errorf("the conversation could not start: %s", cmp.Or(lastLine(logPath), "it said nothing about why"))
		case <-ctx.Done():
			go c.end()
			return nil, fmt.Errorf("the conversation did not start in time: %w", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	return c, nil
}

// sever cuts every link the conversation has or is given from here on. first
// is false when that was done already.
func (c *conversation) sever(why error) (first bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cut != nil {
		return false
	}
	c.cut = why
	for _, cancel := range c.links {
		cancel(why)
	}
	return true
}

var errDisconnected = errors.New("this device was disconnected")

// disconnect cuts the links there are and refuses those that windows make by
// themselves. cut is false when there was none.
func (c *conversation) disconnect() (cut bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.disconnected, c.refused = true, time.Time{}
	for _, cancel := range c.links {
		cancel(errDisconnected)
	}
	return len(c.links) > 0
}

// reopen is the person at the device having gone back.
func (c *conversation) reopen() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.disconnected = false
}

// olderReturns is how long the windows of a device are told that they were
// disconnected, from the first that hears it. An older device gives up then,
// and does not say when the person goes back: it is let in after this.
const olderReturns = 15 * time.Second

// closedHere says whether to refuse a link because of disconnect.
func (c *conversation) closedHere() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case !c.disconnected:
		return false
	case c.refused.IsZero():
		c.refused = time.Now()
	case time.Since(c.refused) > olderReturns:
		c.disconnected = false
		return false
	}
	return true
}

// end has the conversation save and end, and waits until it has. Links it
// still has carry its goodbye.
func (c *conversation) end() {
	c.ending.Do(func() { _ = c.lifeline.Close() })
	select {
	case <-c.done:
	case <-time.After(endWait):
		_ = c.process.Kill()
		<-c.done
	}
}

func (c *conversation) over() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// link registers a connection, whose context ends when it must be cut.
func (c *conversation) link(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cut != nil {
		cancel(c.cut)
	}
	if c.disconnected {
		cancel(errDisconnected)
	}
	c.links[ctx] = cancel
	return ctx, func() {
		cancel(nil)
		c.mu.Lock()
		delete(c.links, ctx)
		c.mu.Unlock()
	}
}

func (c *conversation) linked() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.links)
}

func lastLine(path string) (last string) {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		if line := strings.TrimSpace(scan.Text()); line != "" {
			last = line
		}
	}
	return last
}

func pruneLogs(dir string) {
	// Their names start with the time, so the oldest come first.
	logs, err := filepath.Glob(filepath.Join(dir, "*.log"))
	if err != nil {
		return
	}
	for len(logs) >= keptLogs {
		if err := os.Remove(logs[0]); err != nil && !errors.Is(err, os.ErrNotExist) {
			return
		}
		logs = logs[1:]
	}
}
