// Package localsocket is a Unix socket that only this user's programs on this
// computer can reach: it is in a directory that is this user's alone, which is
// the access check.
package localsocket

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var (
	// ErrUnsupported means this system has no such sockets yet. Windows needs
	// a loopback port and a token where the others use a private directory.
	ErrUnsupported = errors.New("not available on this system")
	// ErrTaken means a running program already listens there.
	ErrTaken = errors.New("another program is already listening")
	// ErrNobody means nothing answers there.
	ErrNobody = errors.New("nothing is listening")
)

const (
	// dialTimeout bounds finding out whether anyone listens. Usually the
	// answer is at once, either way.
	dialTimeout = 200 * time.Millisecond
	// LineLimit is the longest line an agent or its window reads: a pasted
	// picture, in base64, is the largest thing sent.
	LineLimit = 48 << 20
	// longest is what every system fits in a socket's address.
	longest = 100
)

// Supported says whether this system has such sockets at all.
func Supported() bool { return runtime.GOOS != "windows" }

// Dir is the user's directory for name's sockets. The runtime directory is
// cleaned at logout; the shared temporary directory needs the uid in the name.
func Dir(name string) string {
	if dir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); dir != "" {
		return filepath.Join(dir, name)
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("%s-%d", name, os.Getuid()))
}

// Fit is path, or where it does not fit in a socket's address the file short
// in a directory under /tmp that is just as private. macOS's temporary
// directory alone uses half of what fits.
func Fit(path, name, short string) string {
	if len(path) <= longest {
		return path
	}
	return filepath.Join("/tmp", fmt.Sprintf("%s-%d", name, os.Getuid()), short)
}

// Dial connects to the socket at path. ErrNobody when nothing listens.
func Dial(ctx context.Context, path string) (net.Conn, error) {
	if !Supported() {
		return nil, ErrUnsupported
	}
	if err := Private(filepath.Dir(path)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNobody
		}
		return nil, err
	}
	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, ErrNobody
	}
	return conn, nil
}

// Answers says whether anyone listens at path.
func Answers(path string) bool {
	conn, err := Dial(context.Background(), path)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// Listen takes the socket at path, making its directory if it is not there.
// One left by a program that died is replaced. ErrTaken when one is running.
func Listen(ctx context.Context, path string) (net.Listener, error) {
	if !Supported() {
		return nil, ErrUnsupported
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	if err := Private(filepath.Dir(path)); err != nil {
		return nil, err
	}
	var config net.ListenConfig
	listener, err := config.Listen(ctx, "unix", path)
	if err == nil {
		return listener, nil
	}
	if Answers(path) {
		return nil, ErrTaken
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove the stale socket %s: %w", path, err)
	}
	if listener, err = config.Listen(ctx, "unix", path); err != nil {
		return nil, fmt.Errorf("listen on %s: %w", path, err)
	}
	return listener, nil
}
