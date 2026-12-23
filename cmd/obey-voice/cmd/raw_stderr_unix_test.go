//go:build !windows

package cmd

import "golang.org/x/sys/unix"

// writeRawStderr writes the descriptor directly: an os.NewFile wrapper owns fd 2
// and its finalizer can close stderr during an unrelated test.
func writeRawStderr(text string) error {
	_, err := unix.Write(unix.Stderr, []byte(text))
	return err
}
