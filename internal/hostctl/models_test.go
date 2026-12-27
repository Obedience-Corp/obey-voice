package hostctl

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/host"
)

func TestASlowReadOfTheModelsIsAProblemUntilItEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &Process{Conversations: func() []host.Conversation { return nil }}
		answered := make(chan error)
		go p.checkModels(t.Context(), func() error { return <-answered })
		time.Sleep(modelsWait - time.Second)
		if got := p.status().Problem; got != "" {
			t.Fatalf("at first: %q", got)
		}
		time.Sleep(2 * time.Second)
		if got := p.status().Problem; !strings.Contains(got, "still waiting to read its models folder") {
			t.Fatalf("after a while: %q", got)
		}
		if got := p.Blocked(); !strings.Contains(got, "read its models") {
			t.Fatalf("told to a device: %q", got)
		}
		answered <- nil
		synctest.Wait()
		if got := p.status().Problem; got != "" {
			t.Fatalf("once read: %q", got)
		}
		if got := p.Blocked(); got != "" {
			t.Fatalf("told to a device once read: %q", got)
		}
	})
}

func TestARefusedReadOfTheModelsIsTriedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &Process{Conversations: func() []host.Conversation { return nil }}
		var allowed atomic.Bool
		go p.checkModels(t.Context(), func() error {
			if allowed.Load() {
				return nil
			}
			return &fs.PathError{Op: "open", Path: "models", Err: fs.ErrPermission}
		})
		synctest.Wait()
		if got := p.status().Problem; got == "" || strings.Contains(got, "still waiting") {
			t.Fatalf("refused: %q", got)
		}
		allowed.Store(true)
		time.Sleep(modelsRetry + time.Second)
		if got := p.status().Problem; got != "" {
			t.Fatalf("once allowed: %q", got)
		}
	})
}

func TestCheckingTheModelsEndsWithTheHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &Process{}
		ctx, cancel := context.WithCancel(t.Context())
		never, ended := make(chan error), make(chan struct{})
		go func() {
			p.checkModels(ctx, func() error { return <-never })
			close(ended)
		}()
		time.Sleep(time.Minute)
		cancel()
		<-ended
		close(never)
	})
}

func TestModelsProblemSaysWhereToAllowIt(t *testing.T) {
	for _, refused := range []bool{true, false} {
		if got := modelsProblem("darwin", refused); !strings.Contains(got, "System Settings, Privacy & Security, Files and Folders") {
			t.Error(got)
		}
		if got := modelsProblem("linux", refused); strings.Contains(got, "macOS") || strings.Contains(got, "System Settings") {
			t.Error(got)
		}
	}
}

func TestReadSomeFollowsLinks(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may read everything")
	}
	drive, models := t.TempDir(), t.TempDir()
	file := filepath.Join(drive, "voice", "weights")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("weights"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"voice": filepath.Join(drive, "voice"), "unplugged": filepath.Join(drive, "gone")} {
		if err := os.Symlink(target, filepath.Join(models, name)); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "models")
	if err := os.Symlink(models, link); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(readSome(link), readSome(filepath.Join(drive, "none"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	if err := readSome(link); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("a file that may not be read: %v", err)
	}
}

func TestNotStartedNamesALogOnlyWhenItSaysSomething(t *testing.T) {
	for _, c := range []struct {
		system string
		logged bool
		want   string
	}{{"darwin", true, "/x/host.log"}, {"darwin", false, "macOS"}, {"linux", true, "/x/host.log"}, {"linux", false, "journalctl --user"}} {
		got := notStarted(c.system, "/x/host.log", c.logged).Error()
		if !strings.Contains(got, c.want) || !c.logged && strings.Contains(got, "host.log") {
			t.Errorf("%s, %v: %s", c.system, c.logged, got)
		}
	}
}
