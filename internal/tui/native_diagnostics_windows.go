//go:build windows

package tui

import (
	"os"
	"path/filepath"

	"github.com/Obedience-Corp/obey-voice/internal/nativestderr"
)

func redirectNativeDiagnostics(path string) (func() error, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	restore, err := nativestderr.Redirect(file)
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() error {
		restore()
		return file.Close()
	}, nil
}
