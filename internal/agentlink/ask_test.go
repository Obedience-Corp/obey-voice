//go:build !windows

package agentlink

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Obedience-Corp/obey-voice/internal/persona"
	"github.com/Obedience-Corp/obey-voice/internal/tui"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func TestAWatcherIsToldOfTheEndAndOfCopies(t *testing.T) {
	server, chat := serving(t)
	early := dial(t)
	if err := early.Send(Request{Method: MethodWatch, Protocol: Protocol}); err != nil {
		t.Fatal(err)
	}
	until(t, "the watcher", func() bool { _, ok := last[tui.WatchMsg](chat); return ok })
	server.Copy(tui.Copied{Text: "copied"})
	next(t, early, EventCopy)
	server.End(Ended{Saved: "s1"})
	late := dial(t)
	if err := late.Send(Request{Method: MethodWatch, Protocol: Protocol}); err != nil {
		t.Fatal(err)
	}
	for _, conn := range []*Conn{early, late} {
		if e := next(t, conn, EventLeft); !strings.Contains(string(e.Data), "s1") {
			t.Fatalf("told %s", e.Data)
		}
	}
	if !server.Told() {
		t.Fatal("nobody counts as told")
	}
}

func TestPicturesAndPersonasOfTheOtherComputer(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	serving(t)
	conn := dial(t)
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	ref, err := chatmedia.DefaultStore().Import("drawing.png", data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := conn.Picture(ref.ID, ref.Format); err != nil || len(got) == 0 {
		t.Fatalf("%d bytes, %v", len(got), err)
	}
	// Only what the store holds can be asked for, whatever the name says.
	secret := filepath.Join(config.ConfigDir(), "secret.png")
	if err := os.WriteFile(secret, data.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{strings.Repeat("a", 64), "../secret", strings.TrimSuffix(secret, ".png"), ""} {
		if _, err := conn.Picture(name, "png"); err == nil || errors.Is(err, ErrCutOff) {
			t.Errorf("%q: %v", name, err)
		}
	}
	cfg, err := config.LoadRaw()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Nova", "Off"} {
		p, err := persona.Create(cfg, name)
		if err != nil {
			t.Fatal(err)
		}
		if p.Inactive = name == "Off"; p.Inactive {
			if err := persona.Write(p, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	all, err := conn.Personas()
	if err != nil || len(all) != 1 || all[0].DisplayName != "Nova" {
		t.Fatalf("%+v, %v", all, err)
	}
}
