package hostctl

import (
	"context"
	"os/exec"
	"runtime"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/service"
)

const awakeEvery = 2 * time.Second

// KeepAwake keeps the computer from sleeping for want of use while a device is
// connected to a conversation or its recording is worked on, until ctx ends. A computer that cannot be kept
// awake sleeps as it would.
func (p *Process) KeepAwake(ctx context.Context) {
	p.keepAwake(ctx, func() (func(), error) { return holdUntilReleased(awakeCommand(runtime.GOOS)) })
}

func (p *Process) keepAwake(ctx context.Context, hold func() (release func(), err error)) {
	release := func() {}
	defer func() { release() }()
	held := false
	for {
		if linked := p.linked(); linked != held {
			held = linked
			release()
			release = func() {}
			if linked {
				if let, err := hold(); err == nil {
					release = let
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(awakeEvery):
		}
	}
}

func (p *Process) linked() bool {
	for _, c := range p.Conversations() {
		if c.Links > 0 {
			return true
		}
	}
	return p.Busy != nil && p.Busy()
}

// awakeCommand keeps the computer awake for as long as cat runs, which is
// until its input closes: also when the host is killed.
func awakeCommand(system string) []string {
	if system == "darwin" {
		return []string{"/usr/bin/caffeinate", "-i", "/bin/cat"}
	}
	return []string{"systemd-inhibit", "--what=idle", "--mode=block", "--who=Obey Voice", "--why=A device is using it", "cat"}
}

func holdUntilReleased(command []string) (release func(), err error) {
	cmd := exec.Command(command[0], command[1:]...)
	service.Detach(cmd)
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(ended)
	}()
	return func() {
		_ = input.Close()
		select {
		case <-ended:
		case <-time.After(time.Second):
			_ = cmd.Process.Kill()
		}
	}, nil
}
