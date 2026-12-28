package hostctl

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// macOS asks a person before a program reads some folders, a removable drive
// among them, and the program waits for the answer. A models folder can be on
// one, so the host reads it as it starts, while whoever turned it on is there.
var (
	modelsWait  = 4 * time.Second
	modelsRetry = 10 * time.Second
)

// CheckModels reads a little of the models folder, and until it can, says so
// in the status. It returns once it could, or when ctx ends.
func (p *Process) CheckModels(ctx context.Context, dir string) {
	p.checkModels(ctx, func() error { return readSome(dir) })
}

func (p *Process) checkModels(ctx context.Context, read func() error) {
	defer p.setProblem("")
	for {
		done := make(chan error, 1)
		go func() { done <- read() }()
		slow := time.NewTimer(modelsWait)
		var err error
		for waiting := true; waiting; {
			select {
			case err = <-done:
				waiting = false
			case <-slow.C:
				p.setProblem(modelsProblem(runtime.GOOS, false))
			case <-ctx.Done():
				slow.Stop()
				return
			}
		}
		slow.Stop()
		if !errors.Is(err, fs.ErrPermission) {
			return
		}
		p.setProblem(modelsProblem(runtime.GOOS, true))
		select {
		case <-ctx.Done():
			return
		case <-time.After(modelsRetry):
		}
	}
}

func (p *Process) setProblem(problem string) {
	p.mu.Lock()
	p.problem = problem
	p.mu.Unlock()
}

// Blocked is why conversations cannot start now, for the person at a device,
// or "".
func (p *Process) Blocked() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.problem == "":
		return ""
	case runtime.GOOS == "darwin":
		return p.Name + " has not been allowed to read its models yet. If macOS is asking there, choose Allow. Then try again"
	default:
		return p.Name + " cannot read its models folder. Check the folder's permissions there. Then try again"
	}
}

func modelsProblem(system string, refused bool) string {
	const settings = "System Settings, Privacy & Security, Files and Folders"
	name := config.CurrentProduct().Name
	switch {
	case system != "darwin" && refused:
		return name + " may not read its models folder, so conversations from your devices can fail. Check the folder's permissions."
	case system != "darwin":
		return name + " is still waiting to read its models folder. Until it can, conversations from your devices wait too."
	case refused:
		return "macOS does not let " + name + " read its models folder, so conversations from your devices can fail. Allow it in " + settings + ", then turn this off and on."
	default:
		return name + " is still waiting to read its models folder. If macOS is asking about access to files, choose Allow. You can also allow it in " + settings + "."
	}
}

// readSome reads the start of one file under each entry of dir, through links:
// each can be on another drive. Only a refusal is an error.
func readSome(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return refusedOnly(err)
	}
	for _, entry := range entries {
		if _, err := readFirst(filepath.Join(dir, entry.Name()), 4); err != nil {
			return err
		}
	}
	return nil
}

// readFirst reads from the first file it finds, at most depth folders down.
func readFirst(path string, depth int) (found bool, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, refusedOnly(err)
	}
	if info.Mode().IsRegular() {
		f, err := os.Open(path)
		if err != nil {
			return false, refusedOnly(err)
		}
		defer f.Close()
		_, err = f.Read(make([]byte, 1))
		if errors.Is(err, io.EOF) {
			err = nil
		}
		return true, refusedOnly(err)
	}
	if !info.IsDir() || depth == 0 {
		return false, nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return false, refusedOnly(err)
	}
	for _, entry := range entries {
		if found, err := readFirst(filepath.Join(path, entry.Name()), depth-1); found || err != nil {
			return found, err
		}
	}
	return false, nil
}

func refusedOnly(err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return err
	}
	return nil
}
