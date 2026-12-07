package brain

import (
	"context"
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
