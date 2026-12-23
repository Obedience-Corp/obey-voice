package agentlink

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
)

// Supported says whether this system has an agent socket at all.
func Supported() bool { return supported }

// Running says whether an agent for the product answers.
func Running(slug string) bool { return Answers(SocketPath(slug)) }

// Answers says whether an agent is listening at path.
func Answers(path string) bool {
	if !supported || private(filepath.Dir(path)) != nil {
		return false
	}
	conn, err := net.DialTimeout("unix", path, dialTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// Conn is a client's connection, past the agent's hello.
type Conn struct {
	Hello Hello

	conn io.ReadWriteCloser
	scan *bufio.Scanner
	mu   sync.Mutex
	enc  *json.Encoder
}

// Dial connects to the product's agent and reads who answered. ErrNoAgent
// when nothing does; an agent speaking another protocol is an error that
// says to restart it.
func Dial(ctx context.Context, slug string) (*Conn, error) {
	conn, err := DialSocket(ctx, SocketPath(slug))
	if err != nil {
		return nil, err
	}
	return Open(ctx, conn)
}

// DialSocket connects to the agent at path without reading anything from it.
// It is the same check of the directory and the same ErrNoAgent as Dial.
func DialSocket(ctx context.Context, path string) (net.Conn, error) {
	if !supported {
		return nil, ErrUnsupported
	}
	if err := private(filepath.Dir(path)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNoAgent
		}
		return nil, err
	}
	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, ErrNoAgent
	}
	return conn, nil
}

// Open reads the agent's hello from a connection that reaches one, whatever
// carries it: a socket on this computer, or a link through a host on another.
// It owns link, and closes it on an error.
func Open(ctx context.Context, link io.ReadWriteCloser) (*Conn, error) {
	c := &Conn{conn: link, scan: bufio.NewScanner(link), enc: json.NewEncoder(link)}
	c.scan.Buffer(make([]byte, 1<<16), LineLimit)
	// Reading takes no context: closing the link is what ends it.
	stop := context.AfterFunc(ctx, func() { _ = link.Close() })
	first, ok := c.Next()
	if !stop() {
		return nil, ctx.Err()
	}
	if !ok || first.Event != EventHello || json.Unmarshal(first.Data, &c.Hello) != nil {
		_ = link.Close()
		return nil, ErrNoHello
	}
	if c.Hello.Protocol != Protocol {
		_ = link.Close()
		return nil, &MismatchError{Agent: c.Hello.Protocol, Name: c.Hello.Name}
	}
	return c, nil
}

// ErrNoHello is a connection that ended before the agent said who it is.
var ErrNoHello = errors.New("agentlink: the agent did not say hello")

// MismatchError is an agent started by another version of the program.
type MismatchError struct {
	Agent int
	Name  string
}

func (e *MismatchError) Error() string {
	return fmt.Sprintf("%s is running from another version of this program (it speaks protocol %d, this speaks %d). Restart it", e.Name, e.Agent, Protocol)
}

// Send writes one request. An error is the connection gone, which Next
// reports too.
func (c *Conn) Send(r Request) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enc.Encode(r)
}

// Next is the agent's next line; ok is false when the connection ends.
func (c *Conn) Next() (Event, bool) {
	for c.scan.Scan() {
		var e Event
		if json.Unmarshal(c.scan.Bytes(), &e) == nil && e.Event != "" {
			return e, true
		}
	}
	return Event{}, false
}

// Close ends the connection.
func (c *Conn) Close() error { return c.conn.Close() }

// Stop asks the product's agent to end and waits until it has, or ctx ends.
// ErrNoAgent when none is running.
func Stop(ctx context.Context, slug string) error {
	conn, err := Dial(ctx, slug)
	if err != nil {
		return err
	}
	defer conn.Close()
	done := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer done()
	if err := conn.Send(Request{Method: MethodStop}); err != nil {
		return nil // gone already
	}
	for {
		if _, ok := conn.Next(); !ok {
			return ctx.Err()
		}
	}
}

// Clear asks the product's agent to forget its conversation so far.
// ErrNoAgent when none is running.
func Clear(ctx context.Context, slug string) error {
	conn, err := Dial(ctx, slug)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Send(Request{Method: MethodClear})
}
