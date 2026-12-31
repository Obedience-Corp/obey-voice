//go:build unix

package audiocpp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// One engine serves every Obey Voice process of this user. Each engine has its
// own directory, and holding the write end of its FIFO there is what keeps it
// alive: the kernel drops that hold however a process ends.
//
// The state directory outlives engines. "start" is locked while one starts,
// "current" names the running one, "turn" is held for one request at a time and
// "live" is held shared by conversations that want the engine.

const (
	usersFile = "users"
	// quiet is how long conversations must leave the engine alone before
	// narration takes it, so it does not start between two sentences.
	quiet = 2 * time.Second
)

var errYield = errors.New("a conversation needs the engine")

type current struct {
	Dir       string `json:"dir"`
	Offloaded bool   `json:"offloaded"`
}

// Join connects to the engine already running this model for any Obey Voice
// process, or starts it. options is only called to start one: a loaded engine
// has already taken the memory it checks for. keep is how long the engine stays
// loaded after Close, so that the next user does not wait for it again.
func Join(ctx context.Context, binary, model string, keep time.Duration, options func(context.Context) (Options, error)) (*Server, error) {
	state, err := stateDir(binary, model)
	if err != nil {
		return nil, fmt.Errorf("start audio.cpp: %w", err)
	}
	unlock, err := lock(ctx, filepath.Join(state, "start"), unix.LOCK_EX, 100*time.Millisecond)
	if err != nil {
		return nil, fmt.Errorf("start audio.cpp: %w", err)
	}
	defer unlock()
	if s := joinRunning(ctx, state, keep); s != nil {
		return s, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("start audio.cpp: %w", err)
	}
	o, err := options(ctx)
	if err != nil {
		return nil, err
	}
	s, err := launch(o)
	if err != nil {
		return nil, err
	}
	s.state = state
	raw, err := json.Marshal(current{Dir: s.dir, Offloaded: s.Offloaded})
	if err == nil {
		err = os.WriteFile(filepath.Join(state, "current"), raw, 0o600)
	}
	if err != nil {
		s.Close()
		return nil, fmt.Errorf("start audio.cpp: %w", err)
	}
	s.keep = keep
	if err := s.awaitReady(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func joinRunning(ctx context.Context, state string, keep time.Duration) *Server {
	raw, err := os.ReadFile(filepath.Join(state, "current"))
	if err != nil {
		return nil
	}
	var c current
	if json.Unmarshal(raw, &c) != nil || c.Dir == "" {
		return nil
	}
	fifo := filepath.Join(c.Dir, usersFile)
	users, err := openUsers(fifo)
	if err == nil {
		if admitted(ctx, users, c.Dir) {
			s := newServer(c.Dir, users)
			s.state, s.keep, s.Offloaded = state, keep, c.Offloaded
			if s.awaitReady(ctx) == nil {
				return s
			}
		} else {
			users.Close()
		}
	}
	// Let a stopping engine give its memory back before another one loads.
	for deadline := time.Now().Add(10 * time.Second); ctx.Err() == nil && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(fifo); err != nil {
			break
		}
	}
	return nil
}

// admitted waits for the supervisor to confirm this user. It cannot once it has
// started stopping the engine because the last user left.
func admitted(ctx context.Context, users *os.File, dir string) bool {
	name := rand.Text()
	if _, err := users.WriteString(name + "\n"); err != nil {
		return false
	}
	reply := filepath.Join(dir, "in."+name)
	for !ended(users.Name()) {
		if os.Remove(reply) == nil {
			return true
		}
		if sleep(ctx, 5*time.Millisecond) != nil {
			return false
		}
	}
	return false
}

func openUsers(fifo string) (*os.File, error) {
	fd, err := unix.Open(fifo, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), fifo), nil
}

// hold keeps users open for a while in a process of its own, so that it
// outlives this one and the terminal it runs in.
func hold(users *os.File, keep time.Duration) {
	cmd := exec.Command("sleep", strconv.FormatFloat(keep.Seconds(), 'f', -1, 64))
	cmd.Dir, cmd.Stdout = "/", users
	cmd.SysProcAttr = &unix.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }()
	}
}

// ended reports whether the engine behind fifo is gone: opening a FIFO nobody
// reads fails.
func ended(fifo string) bool {
	f, err := openUsers(fifo)
	if err != nil {
		return errors.Is(err, unix.ENXIO) || errors.Is(err, unix.ENOENT)
	}
	f.Close()
	return false
}

// makeUsers creates the FIFO and returns both ends, blocking, as the
// supervisor's shell needs them.
func makeUsers(fifo string) (read, write *os.File, err error) {
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		return nil, nil, err
	}
	// Opening one end waits for the other, so hold both while opening them.
	both, err := unix.Open(fifo, unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	defer unix.Close(both)
	r, err := unix.Open(fifo, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	w, err := unix.Open(fifo, unix.O_WRONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		unix.Close(r)
		return nil, nil, err
	}
	return os.NewFile(uintptr(r), fifo), os.NewFile(uintptr(w), fifo), nil
}

// Turn waits for the engine to be free. Live speech goes ahead of narration:
// when a conversation wants the engine, the context given to narration is
// cancelled and Yielded reports true for it. The returned func ends the turn.
func (s *Server) Turn(ctx context.Context, live bool) (context.Context, func(), error) {
	livePath, turnPath := filepath.Join(s.state, "live"), filepath.Join(s.state, "turn")
	if live {
		leave, err := lock(ctx, livePath, unix.LOCK_SH, 10*time.Millisecond)
		if err != nil {
			return nil, nil, err
		}
		release, err := lock(ctx, turnPath, unix.LOCK_EX, 10*time.Millisecond)
		if err != nil {
			leave()
			return nil, nil, err
		}
		return ctx, func() { release(); leave() }, nil
	}
	for {
		for since := time.Now(); time.Since(since) < quiet; {
			if locked(livePath) {
				since = time.Now()
			}
			if err := sleep(ctx, 50*time.Millisecond); err != nil {
				return nil, nil, err
			}
		}
		release, err := lock(ctx, turnPath, unix.LOCK_EX, 50*time.Millisecond)
		if err != nil {
			return nil, nil, err
		}
		if locked(livePath) {
			release()
			continue
		}
		turn, cancel := context.WithCancelCause(ctx)
		go func() {
			for sleep(turn, 50*time.Millisecond) == nil {
				if locked(livePath) {
					cancel(errYield)
				}
			}
		}()
		return turn, func() { cancel(nil); release() }, nil
	}
}

// Yielded reports whether a turn's context ended to let a conversation speak.
func Yielded(turn context.Context) bool { return errors.Is(context.Cause(turn), errYield) }

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func lock(ctx context.Context, path string, how int, every time.Duration) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := unix.Flock(int(f.Fd()), how|unix.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		if err := sleep(ctx, every); err != nil {
			f.Close()
			return nil, err
		}
	}
}

func locked(path string) bool {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB), unix.EWOULDBLOCK)
}

// stateDir is the same for every process that would load the same model with
// the same engine build.
func stateDir(binary, model string) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(binary); err == nil {
		binary = resolved
	}
	if resolved, err := filepath.EvalSymlinks(model); err == nil {
		model = resolved
	}
	key := binary + "\n" + model
	if info, err := os.Stat(binary); err == nil {
		key += fmt.Sprintf("\n%d %d", info.Size(), info.ModTime().UnixNano())
	}
	dir := filepath.Join(cache, "obey-voice", "engines", fmt.Sprintf("%x", sha256.Sum256([]byte(key)))[:16])
	return dir, os.MkdirAll(dir, 0o700)
}
