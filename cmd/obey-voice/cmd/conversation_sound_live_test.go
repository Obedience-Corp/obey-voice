//go:build !integration && !windows

package cmd

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Obedience-Corp/obey-voice/internal/agentlink"
	"github.com/Obedience-Corp/obey-voice/internal/app"
	"github.com/Obedience-Corp/obey-voice/internal/connect/window"
	"github.com/Obedience-Corp/obey-voice/internal/linksound"
	appTUI "github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/audio"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

// localSound is a scripted device with no link between it and the
// conversation.
type localSound struct{ device *linksound.Scripted }

func (l localSound) Capture() *audio.Capture { c, _ := l.device.Local(); return c }
func (l localSound) Player() audio.Engine    { _, p := l.device.Local(); return p }
func (l localSound) Follow(f linksound.Follower) func() {
	f.Changed(linksound.State{Held: true, EchoRemoved: true})
	return func() {}
}

// TestLiveSound holds a conversation with real models, over a file for a
// microphone and a file for a speaker. It is run by hand, with a disposable
// settings folder whose models_dir has the models:
//
//	LIVE_SOUND=local|link LIVE_SOUND_CONFIG=dir LIVE_SOUND_SCRIPT=a.script LIVE_SOUND_OUT=dir go test -run TestLiveSound ./cmd/obey-voice/cmd
//
// What each took is in dir/log.jsonl. LIVE_SOUND_DELAY is the network's
// delay in each direction, for link.
func TestLiveSound(t *testing.T) {
	how := os.Getenv("LIVE_SOUND")
	if how == "" {
		t.Skip("needs models: see the comment")
	}
	config.SetConfigDirForTest(t, os.Getenv("LIVE_SOUND_CONFIG"))
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	out := os.Getenv("LIVE_SOUND_OUT")
	device, err := linksound.NewScripted(cfg, "file", os.Getenv("LIVE_SOUND_SCRIPT"), out)
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	transcriptLogPath = filepath.Join(out, "events.jsonl")
	defer func() { transcriptLogPath, conversationSound = "", nil }()

	var server *agentlink.Server
	if how == "local" {
		conversationSound = localSound{device}
	} else {
		dir, err := os.MkdirTemp("/tmp", "ls")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		t.Setenv("XDG_RUNTIME_DIR", dir)
		seat := takeConnectedSound()
		defer seat.Close()
		if server, err = agentlink.ListenAt(t.Context(), agentlink.SocketPath("live"), "Live", &appTUI.Agent{}, seat); err != nil {
			t.Fatal(err)
		}
		defer server.Close()
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	build := withConnectedSound(conversationRuntimeBuilderFor(nil, false, false))
	rt, err := build(ctx, func(stage appTUI.BuildStage) { t.Log(stage.Text()) }, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Cleanup()
	if server != nil {
		delay, _ := time.ParseDuration(os.Getenv("LIVE_SOUND_DELAY"))
		go func() {
			_ = window.LendSound(ctx, device, func(ctx context.Context) (*agentlink.Conn, error) {
				conn, err := agentlink.DialSocket(ctx, agentlink.SocketPath("live"))
				if err != nil {
					return nil, err
				}
				return agentlink.Open(ctx, slowly(conn, delay))
			})
		}()
	}
	seconds, _ := strconv.Atoi(os.Getenv("LIVE_SOUND_SECONDS"))
	go func() {
		select {
		case <-device.ScriptDone():
			t.Log("the script is done")
		case <-time.After(time.Duration(max(seconds, 60)) * time.Second):
			t.Error("the script did not finish")
		}
		cancel()
	}()
	rt.Pipeline.StartTimers()
	typed, _ := io.Pipe()
	if err := app.RunWith(ctx, rt.Pipeline, typed, false, false, app.Hooks{}); err != nil && ctx.Err() == nil {
		t.Fatal(err)
	}
}

// slowly delays what goes each way, without making it any narrower.
func slowly(far net.Conn, delay time.Duration) net.Conn {
	if delay == 0 {
		return far
	}
	near, middle := net.Pipe()
	carry := func(to, from net.Conn) {
		type piece struct {
			data []byte
			at   time.Time
		}
		way := make(chan piece, 1<<12)
		go func() {
			defer to.Close()
			for p := range way {
				time.Sleep(time.Until(p.at))
				if _, err := to.Write(p.data); err != nil {
					break
				}
			}
			for range way {
			}
		}()
		defer close(way)
		for {
			buffer := make([]byte, 32<<10)
			n, err := from.Read(buffer)
			if err != nil {
				return
			}
			way <- piece{buffer[:n], time.Now().Add(delay)}
		}
	}
	go carry(far, middle)
	go carry(middle, far)
	return near
}
