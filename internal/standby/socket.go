package standby

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	socketName = "background.sock"

	// dialTimeout bounds finding out whether a background conversation is
	// running. Usually none is, and the chat must not start slower for it.
	dialTimeout = 200 * time.Millisecond

	// parkTimeout bounds how long a chat waits for the background
	// conversation to release the microphone. It opens anyway after that.
	parkTimeout = 5 * time.Second

	lineLimit = 256
)

// ErrUnsupported means this system has no standby yet. Windows needs a
// loopback port and a token where the others use a socket in a private
// directory, and that is not built.
var ErrUnsupported = errors.New("standby: not available on this system")

var supported = runtime.GOOS != "windows"

// redialEvery is how often a chat with nobody to hold looks again, for a
// background conversation started after it. A var so tests can shrink it.
var redialEvery = 2 * time.Second

// ErrTaken means another background conversation for this product already
// listens.
var ErrTaken = errors.New("standby: a background conversation is already running")

// socketPath is per user and per product, so two products on one machine do
// not pause each other. The runtime directory is cleaned at logout; the
// shared temporary directory needs the uid in the name.
func socketPath(slug string) string {
	if dir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); dir != "" {
		return filepath.Join(dir, slug, socketName)
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("%s-%d", slug, os.Getuid()), socketName)
}

// Listener is the background conversation's side: it turns connections that
// say "hold" into holds on its gate.
type Listener struct {
	gate     *Gate
	listener net.Listener
	path     string
	stop     context.CancelFunc
	wg       sync.WaitGroup

	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

// Listen starts accepting holds for the product named by slug. The directory
// the socket lives in is 0700, which is the access check: only this user can
// pause this user's assistant.
func Listen(ctx context.Context, slug string, gate *Gate) (*Listener, error) {
	if !supported {
		return nil, ErrUnsupported
	}
	path := socketPath(slug)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("standby: create %s: %w", filepath.Dir(path), err)
	}
	var config net.ListenConfig
	listener, err := config.Listen(ctx, "unix", path)
	if err != nil {
		// A socket file that still answers belongs to a live conversation. One
		// that does not was left by a conversation that died.
		if conn, dialErr := net.DialTimeout("unix", path, dialTimeout); dialErr == nil {
			_ = conn.Close()
			return nil, ErrTaken
		}
		if rmErr := os.Remove(path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return nil, fmt.Errorf("standby: remove the stale socket %s: %w", path, rmErr)
		}
		if listener, err = config.Listen(ctx, "unix", path); err != nil {
			return nil, fmt.Errorf("standby: listen on %s: %w", path, err)
		}
	}
	ctx, stop := context.WithCancel(ctx)
	l := &Listener{gate: gate, listener: listener, path: path, stop: stop, conns: make(map[net.Conn]struct{})}
	l.wg.Add(1)
	go l.accept(ctx)
	return l, nil
}

// Close stops listening, drops every holder and removes the socket.
func (l *Listener) Close() {
	l.stop()
	_ = l.listener.Close()
	l.mu.Lock()
	for conn := range l.conns {
		_ = conn.Close()
	}
	l.mu.Unlock()
	l.wg.Wait()
	_ = os.Remove(l.path)
}

func (l *Listener) accept(ctx context.Context) {
	defer l.wg.Done()
	for {
		conn, err := l.listener.Accept()
		if err != nil {
			return
		}
		l.mu.Lock()
		l.conns[conn] = struct{}{}
		l.mu.Unlock()
		l.wg.Add(1)
		go func() {
			defer l.wg.Done()
			l.serve(ctx, conn)
			_ = conn.Close()
			l.mu.Lock()
			delete(l.conns, conn)
			l.mu.Unlock()
		}()
	}
}

// serve handles one connection: the line "hold", answered "ok" once the loop
// is parked, and then nothing until the holder goes away.
func (l *Listener) serve(ctx context.Context, conn net.Conn) {
	reader := bufio.NewReader(io.LimitReader(conn, lineLimit))
	_ = conn.SetReadDeadline(time.Now().Add(parkTimeout))
	line, err := reader.ReadString('\n')
	if err != nil {
		return // a liveness probe, or nobody
	}
	if strings.TrimSpace(line) != "hold" {
		_, _ = io.WriteString(conn, "error: unknown command\n")
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	waitCtx, cancel := context.WithTimeout(ctx, parkTimeout)
	l.gate.Hold(waitCtx)
	cancel()
	defer l.gate.Release()
	if _, err := io.WriteString(conn, "ok\n"); err != nil {
		return
	}
	// The hold lasts as long as the connection: any read result is the end.
	_, _ = io.Copy(io.Discard, conn)
}

// Keep holds the product's background conversation paused for as long as the
// chat calling it runs, whichever of the two started first. It returns after
// a background conversation already running has released the microphone;
// usually none is, which costs at most the dial timeout. After that it keeps
// looking, so one started later, or restarted, is paused too. release ends
// it, and so does this process ending.
func Keep(ctx context.Context, slug string) (release func()) {
	if !supported {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	conn := hold(ctx, slug)
	go func() {
		defer close(done)
		for {
			if conn != nil {
				stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
				// Held until the background conversation goes away or the
				// chat does: any read result is one or the other.
				_, _ = io.Copy(io.Discard, conn)
				stop()
				_ = conn.Close()
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(redialEvery):
			}
			conn = hold(ctx, slug)
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
}

// hold dials the background conversation and asks it to stand aside. It
// returns the connection that keeps it there, once the microphone is
// released, or nil when nobody is listening.
func hold(ctx context.Context, slug string) net.Conn {
	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", socketPath(slug))
	if err != nil {
		return nil
	}
	_ = conn.SetDeadline(time.Now().Add(2 * parkTimeout))
	if _, err := io.WriteString(conn, "hold\n"); err != nil {
		_ = conn.Close()
		return nil
	}
	reply, err := bufio.NewReader(io.LimitReader(conn, lineLimit)).ReadString('\n')
	if err != nil || strings.TrimSpace(reply) != "ok" {
		_ = conn.Close()
		return nil
	}
	_ = conn.SetDeadline(time.Time{})
	return conn
}
