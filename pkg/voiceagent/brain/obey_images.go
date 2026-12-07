package brain

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/chatmedia"
)

// ValidateImages checks durable input before the turn starts. Whether the
// model can view images is decided by the daemon, which refuses the run with
// its own error and leaves Voice's history unchanged.
func (b *ObeyBrain) ValidateImages(ctx context.Context, refs []chatmedia.Ref) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return checkImages(refs, storeImageLimit)
}

// obeyImageFiles writes the pictures a run carries to a private directory, as
// the model receives them, for the SDK to pass with --file. Each turn is a new
// run, so the pictures of earlier working turns go with it, as Codex does
// without a thread. The returned cleanup removes the directory.
func (b *ObeyBrain) obeyImageFiles(opts StreamOptions) ([]string, func(), error) {
	if len(opts.Attachments) > chatmedia.MaxAttachments {
		return nil, func() {}, fmt.Errorf("at most four images may be attached")
	}
	b.mu.Lock()
	var refs []chatmedia.Ref
	for _, turn := range b.working {
		refs = append(refs, turn.Attachments...)
	}
	b.mu.Unlock()
	refs = append(refs, opts.Attachments...)
	return writeObeyImages(refs)
}

// writeObeyImages writes the pictures to a private temporary directory for
// obey to read; cleanup removes them.
func writeObeyImages(refs []chatmedia.Ref) ([]string, func(), error) {
	if len(refs) == 0 {
		return nil, func() {}, nil
	}
	dir, err := os.MkdirTemp("", "obey-voice-images-")
	if err != nil {
		return nil, func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	var files []string
	var writeErr error
	err = eachModelImage(refs, storeImageLimit, func(_, mediaType string, data []byte) {
		if writeErr != nil {
			return
		}
		path := filepath.Join(dir, fmt.Sprintf("image-%d.%s", len(files)+1, strings.TrimPrefix(mediaType, "image/")))
		if writeErr = os.WriteFile(path, data, 0o600); writeErr == nil {
			files = append(files, path)
		}
	})
	if err == nil {
		err = writeErr
	}
	if err != nil {
		cleanup()
		return nil, func() {}, err
	}
	return files, cleanup, nil
}
