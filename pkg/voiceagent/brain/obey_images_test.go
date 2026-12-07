package brain

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/Obedience-Corp/obey-go-sdk/pkg/obey"
	"github.com/Obedience-Corp/obey-voice/internal/testmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func TestObeySendsImagesAsFiles(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	earlier := importImage(t, "earlier.png", testmedia.SolidPNG(40))
	now := importImage(t, "now.png", testmedia.PNG())
	var seen []string
	b := obeyTestBrain(func(_ context.Context, _ string, opts *obey.RunOptions, _ func(obey.Event) error) (*obey.Result, error) {
		for _, f := range opts.Files {
			if _, err := os.Stat(f); err != nil {
				t.Errorf("file not readable during the run: %v", err)
			}
		}
		seen = append([]string(nil), opts.Files...)
		return &obey.Result{Text: "Ada: A picture."}, nil
	})
	b.LoadHistory([]Turn{{Role: "user", Content: "first", Attachments: []chatmedia.Ref{earlier}}, {Role: "assistant", Content: "ok"}})
	if err := b.ValidateImages(context.Background(), []chatmedia.Ref{now}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ThinkFull(context.Background(), "What is this?", StreamOptions{Attachments: []chatmedia.Ref{now}}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("files = %v, want the earlier and the new picture", seen)
	}
	for _, f := range seen {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Fatalf("file %s left after the run", f)
		}
	}
}

func TestObeyResendsWithoutPicturesTheModelRefuses(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	pic := importImage(t, "pic.png", testmedia.PNG())
	var calls [][]string
	b := obeyTestBrain(func(_ context.Context, _ string, opts *obey.RunOptions, _ func(obey.Event) error) (*obey.Result, error) {
		calls = append(calls, append([]string(nil), opts.Files...))
		if len(opts.Files) > 0 {
			return nil, errors.New("provider error 7009: CONTEXT_COUNT_UNKNOWN: assembled request cost has unknown components")
		}
		return &obey.Result{Text: "Ada: I cannot see pictures."}, nil
	})
	var withheld []chatmedia.Ref
	opts := StreamOptions{Attachments: []chatmedia.Ref{pic}, OnImagesWithheld: func(_ string, refs []chatmedia.Ref) { withheld = append(withheld, refs...) }}
	if _, err := b.ThinkFull(context.Background(), "Look.", opts); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || len(calls[0]) != 1 || len(calls[1]) != 0 {
		t.Fatalf("runs = %v, want one with the picture then one without", calls)
	}
	if len(withheld) != 1 {
		t.Fatalf("withheld = %v", withheld)
	}
	// The next turn sends no pictures, including the earlier one, and makes one run.
	calls = nil
	if _, err := b.ThinkFull(context.Background(), "And now?", opts); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || len(calls[0]) != 0 || len(withheld) != 2 {
		t.Fatalf("runs = %v withheld = %d", calls, len(withheld))
	}
}

func TestObeyDoesNotResendAfterOutput(t *testing.T) {
	config.SetConfigDirForTest(t, t.TempDir())
	pic := importImage(t, "pic.png", testmedia.PNG())
	runs := 0
	b := obeyTestBrain(func(_ context.Context, _ string, _ *obey.RunOptions, emit func(obey.Event) error) (*obey.Result, error) {
		runs++
		_ = emit(obey.Event{ToolCall: &obey.ToolCall{CallID: "1", Name: "shell"}})
		return nil, errors.New("CONTEXT_COUNT_UNKNOWN")
	})
	if _, err := b.ThinkFull(context.Background(), "Look.", StreamOptions{Attachments: []chatmedia.Ref{pic}}); err == nil || runs != 1 {
		t.Fatalf("err = %v runs = %d, want the error and one run", err, runs)
	}
}
