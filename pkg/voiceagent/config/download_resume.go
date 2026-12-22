package config

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// resumeAttempts is how many tries in a row may bring nothing before a
// resumable download gives up. Any progress starts the count again.
const resumeAttempts = 6

// resumeWait is the pause before retry n, starting at 1.
var resumeWait = func(n int) time.Duration { return time.Second << min(n, 5) }

// downloadResumable downloads a file of known size and checksum into path. What
// arrives is kept in path+".part", so a dropped connection, a cancel or a
// restart continues where it stopped.
func downloadResumable(ctx context.Context, path, url, name string, size int64, sha256Hex string, onProgress func(bytes, total int64)) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("download %s: %w", name, err)
	}
	part := path + ".part"
	f, err := os.OpenFile(part, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return fmt.Errorf("download %s: %w", name, err)
	}
	defer f.Close()

	hasher := sha256.New()
	have, err := io.Copy(hasher, contextReader{ctx, f})
	if err != nil {
		return fmt.Errorf("download %s: read the part already here: %w", name, err)
	}
	restart := func() error {
		hasher.Reset()
		have = 0
		if err := f.Truncate(0); err != nil {
			return err
		}
		_, err := f.Seek(0, io.SeekStart)
		return err
	}
	if have > size {
		if err := restart(); err != nil {
			return fmt.Errorf("download %s: %w", name, err)
		}
	}

	for failed := 0; have < size; {
		before := have
		err := func() error {
			resp, err := openDownloadFrom(ctx, url, name, have)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if have > 0 && resp.StatusCode != http.StatusPartialContent {
				if err := restart(); err != nil {
					return err
				}
			}
			start := have
			n, err := copyBodyVerified(io.MultiWriter(f, hasher), io.LimitReader(resp.Body, size-start), size, name, "", func(bytes, _ int64) {
				if onProgress != nil {
					onProgress(start+bytes, size)
				}
			})
			have = start + n
			if err == nil && have < size {
				err = fmt.Errorf("download %s: the connection closed early", name)
			}
			return err
		}()
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		status, isStatus := errors.AsType[*downloadStatusError](err)
		if _, disk := errors.AsType[*os.PathError](err); disk || isStatus && !status.temporary() {
			return err
		}
		if have > before {
			failed = 0
		}
		if failed++; failed >= resumeAttempts {
			return fmt.Errorf("%w (%.1f of %.1f GB is saved; run it again to continue)", err, float64(have)/1e9, float64(size)/1e9)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(resumeWait(failed)):
		}
	}

	if got := hex.EncodeToString(hasher.Sum(nil)); !strings.EqualFold(got, sha256Hex) {
		f.Close()
		os.Remove(part)
		return fmt.Errorf("download %s: checksum mismatch, got %s want %s; it was deleted, so run it again to start over", name, got, sha256Hex)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("download %s: %w", name, err)
	}
	if err := os.Rename(part, path); err != nil {
		return fmt.Errorf("download %s: %w", name, err)
	}
	return nil
}

// contextReader stops a long local read when ctx ends.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
