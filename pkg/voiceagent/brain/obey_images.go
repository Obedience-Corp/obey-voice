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
	if b.noImages[obeyImageKey(b.cfg.ObeyProvider, b.cfg.ObeyModel)] {
		b.mu.Unlock()
		if len(opts.Attachments) > 0 && opts.OnImagesWithheld != nil {
			opts.OnImagesWithheld(b.cfg.ObeyModel, opts.Attachments)
		}
		return nil, func() {}, nil
	}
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

// obeyRefusedImages reports a daemon refusal caused by the pictures: the
// model cannot view images, or the daemon cannot count what they cost, which
// is how obey refuses images for a local OpenAI-style model.
func obeyRefusedImages(err error) bool {
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "context_count_unknown") {
		return true
	}
	return (strings.Contains(msg, "image") || strings.Contains(msg, "vision")) &&
		(strings.Contains(msg, "not support") || strings.Contains(msg, "unsupported"))
}

func obeyImageKey(provider, model string) string {
	return strings.TrimSpace(provider) + "\x00" + strings.TrimSpace(model)
}

// withholdObeyImages remembers that a provider and model refused pictures,
// so later turns do not send them, or earlier turns' pictures, again.
func (b *ObeyBrain) withholdObeyImages(provider, model string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.noImages == nil {
		b.noImages = map[string]bool{}
	}
	b.noImages[obeyImageKey(provider, model)] = true
}
