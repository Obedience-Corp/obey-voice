//go:build !linux

package hostctl

import "os"

// Restart ends this process as a failure, which has launchd start the new
// program at once. macOS can hang a job of its own that becomes a program it
// has not seen before.
func Restart(string) error {
	os.Exit(75)
	return nil
}
