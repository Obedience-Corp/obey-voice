package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Claims says which conversation process has which saved conversation open.
// Two would overwrite each other's turns. A claim is a lock on a file, so one
// held by a process that dies is let go of with it.
type Claims struct{ Dir string }

// Holder is the conversation that has a session open.
type Holder struct {
	Conversation string `json:"conversation"`
	Device       Device `json:"device"`
}

// Claim is one session, held until Release.
type Claim struct {
	file *os.File
	path string
}

// HeldError is a session another conversation has open.
type HeldError struct{ Holder Holder }

func (e *HeldError) Error() string {
	return fmt.Sprintf("that conversation is open on %s", e.Holder.Device.Name)
}

var errLocked = errors.New("locked")

func (c Claims) path(session string) (string, error) {
	if session == "" || strings.ContainsAny(session, `/\`) || strings.HasPrefix(session, ".") {
		return "", fmt.Errorf("invalid session ID %q", session)
	}
	return filepath.Join(c.Dir, session+".open"), nil
}

// Take claims a session for a conversation, or says who has it: *HeldError.
func (c Claims) Take(session string, by Holder) (*Claim, error) {
	path, err := c.path(session)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return nil, err
	}
	for tries := 0; ; tries++ {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, err
		}
		if err := lockFile(file); err != nil {
			holder := read(file)
			_ = file.Close()
			if !errors.Is(err, errLocked) {
				return nil, fmt.Errorf("claim conversation %s: %w", session, err)
			}
			// Holder locks it for an instant to see whether it can.
			if tries < 5 {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			return nil, &HeldError{holder}
		}
		// Whoever had it removes the file as they let go, and may have done
		// so between the open and the lock: this one would then be a lock on
		// a file nobody else can find.
		locked, statErr := file.Stat()
		named, nameErr := os.Stat(path)
		if statErr != nil || nameErr != nil || !os.SameFile(locked, named) {
			_ = file.Close()
			continue
		}
		data, _ := json.Marshal(by)
		if err = file.Truncate(0); err == nil {
			_, err = file.WriteAt(data, 0)
		}
		claim := &Claim{file: file, path: path}
		if err != nil {
			claim.Release()
			return nil, err
		}
		return claim, nil
	}
}

// Holder is who has a session open, if anyone does.
func (c Claims) Holder(session string) (Holder, bool) {
	path, err := c.path(session)
	if err != nil {
		return Holder{}, false
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return Holder{}, false
	}
	defer file.Close()
	if !errors.Is(lockFile(file), errLocked) {
		return Holder{}, false
	}
	return read(file), true
}

func read(file *os.File) (h Holder) {
	data := make([]byte, 4<<10)
	n, _ := file.ReadAt(data, 0)
	if json.Unmarshal(data[:n], &h) != nil || h.Device.Name == "" {
		// Taken this instant, and not written yet.
		h.Device.Name = "another device"
	}
	return h
}

// Release lets the session go.
func (c *Claim) Release() {
	if c == nil || c.file == nil {
		return
	}
	_ = os.Remove(c.path)
	_ = c.file.Close()
	c.file = nil
}
